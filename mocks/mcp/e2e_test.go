package mcpmock

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStdioServesTheSameProtocol(t *testing.T) {
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"lookup_widget","arguments":{"id":"w-1","password":"hunter2-Zq81"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"no_such_tool"}}`,
		``,
	}, "\n")
	var out, events, logs bytes.Buffer
	if err := ServeStdio(strings.NewReader(in), &out, &events, logPrinter(&logs), nil); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d answers, want 3 (the notification has none): %q", len(lines), lines)
	}
	var second, third rpcReply
	_ = json.Unmarshal([]byte(lines[1]), &second)
	_ = json.Unmarshal([]byte(lines[2]), &third)
	if second.Result["isError"] != false || text(t, second.Result) != "Widget w-100 is in stock (12 units)." {
		t.Errorf("tools/call answered %v", second)
	}
	if third.Error == nil || third.Error.Code != codeInvalidParams {
		t.Errorf("unknown tool answered %+v", third.Error)
	}
	if strings.Contains(events.String(), "hunter2") || strings.Contains(logs.String(), "hunter2") {
		t.Error("the password argument reached the events or the log")
	}
	if !strings.Contains(events.String(), `"kind":"request.received"`) {
		t.Errorf("no request.received event on the stdio session: %s", events.String())
	}
}

func TestStdioRefusesAnUndeclaredOrInvalidSetting(t *testing.T) {
	for name, settings := range map[string]map[string]any{
		"name is not declared":      {"no_such_setting": "x"},
		"tool_error is not allowed": {settingToolError: "explode"},
		"tools is not valid":        {settingTools: "nope"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := ServeStdio(strings.NewReader(""), &out, &out, nil, settings); err == nil {
				t.Error("ServeStdio accepted the setting")
			}
		})
	}
}

// TestTheConformanceSuiteAcceptsTheBuiltBinary builds mcp-mock, serves it and runs the
// suite of this repository against it, so that what is accepted is the binary a user runs.
func TestTheConformanceSuiteAcceptsTheBuiltBinary(t *testing.T) {
	conformance, err := filepath.Abs(filepath.Join("..", "..", "conformance"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(conformance, "go.mod")); err != nil {
		t.Fatalf("the conformance module is required beside this one: %v", err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcp-mock")
	if out, err := exec.Command("go", "build", "-o", bin, "./cmd/mcp-mock").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	srv := exec.Command(bin, "serve", "--control", "127.0.0.1:0")
	stderr, err := srv.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = srv.Process.Signal(syscall.SIGTERM)
		_ = srv.Wait() // a signalled process reports its signal as an error
	})
	urls := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if _, url, ok := strings.Cut(sc.Text(), "control endpoint "); ok {
				urls <- url
			}
		}
	}()
	var url string
	select {
	case url = <-urls:
	case <-time.After(waitFor):
		t.Fatal("mcp-mock serve did not print its control endpoint")
	}
	manifest := filepath.Join(dir, "mocks.manifest.json")
	if err := os.WriteFile(manifest, Manifest(url), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "-C", conformance, "run", "./cmd/mocks-conformance", "--manifest", manifest)
	out, err := cmd.CombinedOutput()
	t.Logf("suite output:\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		t.Fatalf("the suite exited %d", exit.ExitCode())
	} else if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "fail=0") || strings.Contains(string(out), "FAIL ") {
		t.Errorf("the suite did not report fail=0")
	}
}
