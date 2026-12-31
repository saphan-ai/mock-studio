package mcpmock

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
)

// StdioRunID is the run an stdio session belongs to: with no listener and no control
// surface there is one scope, and it needs no assignment.
const StdioRunID = "stdio-run"

// ServeStdio serves one MCP session over the stdio transport: one JSON-RPC message per
// line on in, one per line on out. Events go to events as one JSON object per line.
// settings overrides defaults and is validated like a PUT on the control surface.
func ServeStdio(in io.Reader, out, events io.Writer, logger *log.Logger, settings map[string]any) error {
	declared := map[string]settingDef{}
	for _, d := range settingDefs() {
		declared[d.Name] = d
	}
	for name, v := range settings {
		def, ok := declared[name]
		if !ok {
			return fmt.Errorf("setting %q is not declared by this mock", name)
		}
		if code, msg, _ := def.check(v); code != "" {
			return fmt.Errorf("%s: %s", code, msg)
		}
	}
	var mu sync.Mutex
	seq := 0
	publish := func(kind, direction, summary string, extra map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		seq++
		_, _ = events.Write(append(buildEvent(seq, StdioRunID, kind, direction, summary, extra), '\n')) // a closed events sink must not stop the session
	}
	s := newScope(StdioRunID, publish, logger)
	if err := s.apply(settings); err != nil {
		return err
	}
	publish("scope.opened", "internal", "stdio session opened", nil)
	defer publish("scope.closed", "internal", "stdio session closed", nil)

	r := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := readLine(r)
		if errors.Is(err, errLineTooLong) {
			return fmt.Errorf("a message is over %d bytes", maxBody)
		}
		if len(trimSpace(line)) > 0 {
			rep := s.handleMessage(context.Background(), line, callMeta{httpMethod: "stdio"})
			if rep.body != nil {
				if _, werr := out.Write(append(rep.body, '\n')); werr != nil {
					return werr
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

var errLineTooLong = errors.New("line over the limit")

// readLine reads one line, giving up as soon as it passes maxBody bytes, so a peer that
// never sends a newline cannot make the mock hold more than the limit.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxBody {
			return nil, errLineTooLong
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t' || b[0] == '\r' || b[0] == '\n') {
		b = b[1:]
	}
	return b
}
