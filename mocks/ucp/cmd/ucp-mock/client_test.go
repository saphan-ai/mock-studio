package main

import (
	"bytes"
	"net"
	"strconv"
	"strings"
	"testing"

	ucpmock "github.com/saphan-ai/mock-studio/mocks/ucp"
)

// The client verbs drive a real mock end to end: open a scope, set a rejection, send, read the events.
func TestVerbsDriveTheMock(t *testing.T) {
	m, err := ucpmock.Start(ucpmock.Config{ControlAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close() // only the number was wanted
	var out, errOut bytes.Buffer
	do := func(args ...string) int {
		out.Reset()
		errOut.Reset()
		return run(args, &out, &errOut)
	}
	open := `{"run_id":"verb-run","listener":{"protocol":"tcp","host":"127.0.0.1","port":` + strconv.Itoa(port) + `}}`
	if code := do("call", "--control", m.ControlURL(), "POST", "/_mock/v1/scopes", open); code != 0 || !strings.Contains(out.String(), "HTTP 201") {
		t.Fatalf("open: %d %s%s", code, out.String(), errOut.String())
	}
	server := "127.0.0.1:" + strconv.Itoa(port)
	if code := do("send", "--server", server, "--op", "51"); code != 0 || !strings.Contains(out.String(), `R op=51 trn=01 fields=["A"`) {
		t.Errorf("send: %d %s%s", code, out.String(), errOut.String())
	}
	if code := do("set", "--control", m.ControlURL(), "--run", "verb-run", "--reject-submit", "06"); code != 0 || !strings.Contains(out.String(), "HTTP 200") {
		t.Fatalf("set: %d %s%s", code, out.String(), errOut.String())
	}
	if code := do("send", "--server", server, "--op", "51"); code != 0 || !strings.Contains(out.String(), `["N" "06" "AdC invalid"]`) {
		t.Errorf("rejected send: %d %s%s", code, out.String(), errOut.String())
	}
	if code := do("send", "--server", server, "--op", "9"); code != 2 {
		t.Errorf("unsupported operation: exit %d, want 2", code)
	}
}
