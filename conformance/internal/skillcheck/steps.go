package skillcheck

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A `steps` block is a short script of HTTP calls and stream reads, for an example a shell cannot say
// well (a watch that must be open before the call that changes what it sees). One step per line:
//
//	POST|PUT|GET|DELETE <url> [json body]   the call must answer 2xx; a GET also records
//	                                        metadata.resourceVersion as $RV
//	WATCH <url>                             open a stream of one JSON object per line
//	EXPECT <TYPE> <name>                    the stream's next object has this type and metadata.name
//	EXPECT END                              the stream ends
//	EVENT <kind> <fault>                    the run's event stream shows this event kind with this fault
//
// $CONTROL, $SCOPE and $PORT are the mock's addresses; $RV is the last list's resourceVersion. The run
// an EVENT line reads is the run_id of the first call that opens a scope.

type stepsEnv struct {
	Control string
	Port    int
	Wait    time.Duration
	Redact  func(string) string // redacts what a server sent before it is cut into a message; nil leaves it
}

func (e stepsEnv) redact() func(string) string {
	if e.Redact == nil {
		return func(s string) string { return s }
	}
	return e.Redact
}

type watch struct {
	lines chan string
	ended chan struct{}
}

const (
	streamLine = iota
	streamEnded
	streamTimeout
)

// next returns the stream's next line. A line the stream delivered before it ended is still a line: when a
// line and the end are both ready, the line comes first, so the answer never depends on which the scheduler saw.
func (w *watch) next(wait time.Duration) (string, int) {
	select {
	case l := <-w.lines:
		return l, streamLine
	default:
	}
	select {
	case l := <-w.lines:
		return l, streamLine
	case <-w.ended:
		select {
		case l := <-w.lines:
			return l, streamLine
		default:
			return "", streamEnded
		}
	case <-time.After(wait):
		return "", streamTimeout
	}
}

func runSteps(ctx context.Context, env stepsEnv, text string) error {
	client := &http.Client{}
	subst := strings.NewReplacer("$CONTROL", env.Control, "$SCOPE", "http://127.0.0.1:"+strconv.Itoa(env.Port), "$PORT", strconv.Itoa(env.Port))
	var rv string
	var cur *watch
	var events chan map[string]any
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		verb, rest, _ := strings.Cut(line, " ")
		rest = subst.Replace(strings.ReplaceAll(rest, "$RV", rv))
		url, body, _ := strings.Cut(rest, " ")
		fail := func(format string, a ...any) error {
			return fmt.Errorf("step %q: %s", verb+" "+firstWord(rest), fmt.Sprintf(format, a...))
		}
		switch verb {
		case "POST", "PUT", "GET", "DELETE":
			req, err := http.NewRequestWithContext(ctx, verb, url, strings.NewReader(body))
			if err != nil {
				return fail("%v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return fail("%v", err)
			}
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close() // read in full above
			if resp.StatusCode < 200 || resp.StatusCode > 299 {
				return fail("answered %d: %s", resp.StatusCode, clipBytes(env.redact(), b))
			}
			if verb == "GET" {
				var doc struct {
					Metadata struct {
						ResourceVersion string `json:"resourceVersion"`
					} `json:"metadata"`
				}
				if json.Unmarshal(b, &doc) == nil {
					rv = doc.Metadata.ResourceVersion
				}
			}
			if verb == "POST" && strings.HasSuffix(url, "/_mock/v1/scopes") && events == nil {
				var open struct {
					RunID string `json:"run_id"`
				}
				if json.Unmarshal([]byte(body), &open) == nil && open.RunID != "" {
					var err error
					if events, err = openEvents(ctx, client, env.Control, open.RunID); err != nil {
						return fail("the event stream did not open: %v", err)
					}
				}
			}
		case "WATCH":
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return fail("%v", err)
			}
			resp, err := client.Do(req)
			if err != nil {
				return fail("%v", err)
			}
			if resp.StatusCode != http.StatusOK {
				_ = resp.Body.Close() // the status is the finding
				return fail("answered %d", resp.StatusCode)
			}
			cur = &watch{lines: make(chan string, 64), ended: make(chan struct{})}
			go func(w *watch) {
				defer close(w.ended)
				defer resp.Body.Close()
				sc := bufio.NewScanner(resp.Body)
				sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
				for sc.Scan() {
					if t := strings.TrimSpace(sc.Text()); t != "" {
						w.lines <- t
					}
				}
			}(cur)
		case "EXPECT":
			if cur == nil {
				return fail("there is no WATCH open")
			}
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				return fail("EXPECT needs END or a type and a name")
			}
			if fields[0] == "END" {
				l, state := cur.next(env.Wait)
				switch state {
				case streamLine:
					return fail("the stream did not end: it delivered %s", clip(env.redact(), l))
				case streamTimeout:
					return fail("the stream did not end within %s", env.Wait)
				}
				continue
			}
			if len(fields) != 2 {
				return fail("EXPECT needs a type and a name")
			}
			switch l, state := cur.next(env.Wait); state {
			case streamLine:
				var ev struct {
					Type   string `json:"type"`
					Object struct {
						Metadata struct {
							Name string `json:"name"`
						} `json:"metadata"`
					} `json:"object"`
				}
				if err := json.Unmarshal([]byte(l), &ev); err != nil {
					return fail("the stream delivered a line that is not JSON: %s", clip(env.redact(), l))
				}
				if ev.Type != fields[0] || ev.Object.Metadata.Name != fields[1] {
					return fail("the stream delivered %s %q, not %s %q", ev.Type, ev.Object.Metadata.Name, fields[0], fields[1])
				}
			case streamEnded:
				return fail("the stream ended before delivering %s %s", fields[0], fields[1])
			default:
				return fail("no %s %s within %s", fields[0], fields[1], env.Wait)
			}
		case "EVENT":
			fields := strings.Fields(rest)
			if len(fields) != 2 {
				return fail("EVENT needs a kind and a fault")
			}
			if events == nil {
				return fail("no scope was opened by a POST before this line")
			}
			deadline := time.After(env.Wait)
			for found := false; !found; {
				select {
				case e, ok := <-events:
					if !ok {
						return fail("the event stream ended before the event arrived")
					}
					found = e["kind"] == fields[0] && e["fault"] == fields[1]
				case <-deadline:
					return fail("no %s event naming %s arrived within %s", fields[0], fields[1], env.Wait)
				}
			}
		default:
			return fmt.Errorf("unknown step verb %q", verb)
		}
	}
	return nil
}

func firstWord(s string) string {
	w, _, _ := strings.Cut(s, " ")
	return w
}

func clipBytes(red func(string) string, b []byte) string {
	return clip(red, strings.TrimSpace(string(b)))
}

// openEvents reads the run's server-sent event stream into a channel.
func openEvents(ctx context.Context, client *http.Client, control, runID string) (chan map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, control+"/_mock/v1/events?run_id="+runID, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close() // the status is the finding
		return nil, fmt.Errorf("answered %d", resp.StatusCode)
	}
	out := make(chan map[string]any, 256)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var e map[string]any
			if json.Unmarshal([]byte(data), &e) == nil {
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}
