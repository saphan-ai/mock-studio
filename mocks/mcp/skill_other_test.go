package mcpmock

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	skillDelete = regexp.MustCompile("curl -s -X DELETE http://\\S+?/_mock/v1/scopes/([a-z0-9._-]+)`")
	skillEvents = regexp.MustCompile(`curl -sN '(http://\S+?)(/_mock/v1/events\?run_id=([a-z0-9._-]+))' \| grep --line-buffered '([^']+)'`)
	skillPut    = regexp.MustCompile(`curl -s -X PUT http://\S+/settings -d '(\{"tools".*)'$`)
	skillStdio  = regexp.MustCompile("go -C mocks/mcp run \\./(cmd/mcp-mock) stdio")
)

// TestSkillDeleteEventsAndStdioCommandsRun replays the SKILL.md commands that are not a
// `curl -d` body: the DELETE, the event stream with its grep, and the stdio session.
// The commands are not run as shell lines (no curl, no `go run` here): each is replayed
// against the same code through the Go client, and a command that stops matching its
// pattern fails the test.
func TestSkillDeleteEventsAndStdioCommandsRun(t *testing.T) {
	doc, err := os.ReadFile("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	del, ev, stdio := skillDelete.FindStringSubmatch(text), skillEvents.FindStringSubmatch(text), skillStdio.FindStringSubmatch(text)
	var put []string
	for _, line := range strings.Split(text, "\n") {
		if put = skillPut.FindStringSubmatch(line); put != nil {
			break
		}
	}
	if del == nil || ev == nil || stdio == nil || put == nil {
		t.Fatalf("SKILL.md no longer holds the commands this test replays: delete=%v events=%v stdio=%v put=%v", del != nil, ev != nil, stdio != nil, put != nil)
	}

	h := newHarness(t)
	s := h.open(ev[3])
	s.set(mustDecode(t, put[1]))

	resp, err := http.Get(h.m.ControlURL() + ev[2])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("the events command's stream is %q", ct)
	}
	s.callTool("get_invoice", map[string]any{"id": "inv-42"})
	found := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.Contains(sc.Text(), ev[4]) {
				found <- true
				return
			}
		}
		found <- false
	}()
	select {
	case ok := <-found:
		if !ok {
			t.Errorf("the stream ended without a line matching the example's grep %s", ev[4])
		}
	case <-time.After(waitFor):
		t.Errorf("no event line matched the example's grep %s", ev[4])
	}

	if status, _ := h.control("DELETE", "/scopes/"+del[1], nil); status != http.StatusNoContent {
		t.Errorf("the DELETE example answered %d, want 204", status)
	}

	if _, err := os.Stat(stdio[1]); err != nil {
		t.Errorf("the stdio command names a package that is not there: %v", err)
	}
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	if err := ServeStdio(in, &out, io.Discard, nil, nil); err != nil || !strings.Contains(out.String(), "lookup_widget") {
		t.Errorf("the stdio session did not answer tools/list: %v %q", err, out.String())
	}
}
