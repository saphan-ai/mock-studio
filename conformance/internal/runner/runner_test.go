package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alive reports whether a process with this pid still exists.
func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// waitGone polls until the process is gone or the wait is over.
func waitGone(pid int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return !alive(pid)
}

// startSleeper starts a block whose shell runs a child that sleeps, and returns the child's pid, which the
// block writes to a file once the child exists.
func startSleeper(t *testing.T) (*Background, int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := Shell(context.Background(), t.TempDir(), nil, "sleep 300 &\necho $! > "+pidFile+"\nwait")
	bg, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bg.Stop(time.Second) })
	var pid int
	for i := 0; i < 200 && pid == 0; i++ {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 || !alive(pid) {
		t.Fatalf("the block's child did not start (pid %d)", pid)
	}
	return bg, pid
}

// Stop ends the whole group, the children the block started included.
func TestStopEndsTheWholeGroup(t *testing.T) {
	bg, child := startSleeper(t)
	bg.Stop(2 * time.Second)
	if !waitGone(child, 3*time.Second) {
		t.Fatalf("pid %d, a child of the stopped block, is still running", child)
	}
	if _, ended := bg.Exited(); !ended {
		t.Error("Stop returned before the command ended")
	}
}

// The end of a block's context kills its group as well, not the shell alone.
func TestTheEndOfAShellsContextKillsItsGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	start := time.Now()
	_, err := RunShell(context.Background(), t.TempDir(), nil, "sleep 300 &\necho $! > "+pidFile+"\nwait", 500*time.Millisecond)
	if err == nil {
		t.Fatal("a block that outlives its timeout reported success")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the block was given 500ms and was held for %s", took)
	}
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid == 0 || !waitGone(pid, 3*time.Second) {
		t.Fatalf("pid %d, a child of the timed-out block, is still running", pid)
	}
}

func TestWaitUpSeesTheURLAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	bg, _ := startSleeper(t)
	defer bg.Stop(time.Second)
	if got := bg.WaitUp(context.Background(), srv.URL, 5*time.Second, 20*time.Millisecond); got != Up {
		t.Fatalf("WaitUp = %d, want Up", got)
	}
}

// Only a 200 is up: a server that answers 503 is not.
func TestWaitUpDoesNotCountAnotherStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()
	bg, _ := startSleeper(t)
	defer bg.Stop(time.Second)
	if got := bg.WaitUp(context.Background(), srv.URL, 300*time.Millisecond, 20*time.Millisecond); got != TimedOut {
		t.Fatalf("WaitUp = %d, want TimedOut", got)
	}
}

func TestWaitUpSeesTheCommandEnd(t *testing.T) {
	bg, err := Start(Shell(context.Background(), t.TempDir(), nil, "exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	defer bg.Stop(time.Second)
	if got := bg.WaitUp(context.Background(), "http://127.0.0.1:1/", 10*time.Second, 20*time.Millisecond); got != Ended {
		t.Fatalf("WaitUp = %d, want Ended", got)
	}
	if err, ended := bg.Exited(); !ended || err == nil {
		t.Errorf("Exited = %v, %v; want the failing exit", err, ended)
	}
}

func TestWaitUpSeesTheContextEnd(t *testing.T) {
	bg, _ := startSleeper(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := bg.WaitUp(ctx, "http://127.0.0.1:1/", 10*time.Second, 20*time.Millisecond); got != Canceled {
		t.Fatalf("WaitUp = %d, want Canceled", got)
	}
}

// Standard output is what a caller reads a value from; standard error joins it only when the block fails.
func TestRunShellKeepsStderrAwayFromStdout(t *testing.T) {
	out, err := RunShell(context.Background(), t.TempDir(), nil, "echo out; echo err >&2", time.Minute)
	if err != nil || out != "out\n" {
		t.Fatalf("a passing block gave %q, %v; want %q", out, err, "out\n")
	}
	out, err = RunShell(context.Background(), t.TempDir(), nil, "echo out; echo err >&2; exit 4", time.Minute)
	if err == nil || !strings.Contains(out, "out") || !strings.Contains(out, "err") {
		t.Fatalf("a failing block gave %q, %v; want both streams and an error", out, err)
	}
}

// A block runs with -e: the first failing line ends it.
func TestShellStopsAtTheFirstFailingLine(t *testing.T) {
	out, err := RunShell(context.Background(), t.TempDir(), nil, "false\necho reached", time.Minute)
	if err == nil || strings.Contains(out, "reached") {
		t.Fatalf("the block went on past a failing line: %q, %v", out, err)
	}
}

// A non-nil env is the whole environment of the block; nil is the caller's own.
func TestShellEnvironment(t *testing.T) {
	t.Setenv("RUNNER_TEST_OUTER", "outer")
	out, err := RunShell(context.Background(), t.TempDir(), []string{"RUNNER_TEST_INNER=inner"}, `echo "${RUNNER_TEST_INNER}-${RUNNER_TEST_OUTER}"`, time.Minute)
	if err != nil || out != "inner-\n" {
		t.Fatalf("a block with its own environment saw %q, %v; want %q", out, err, "inner-\n")
	}
	out, err = RunShell(context.Background(), t.TempDir(), nil, `echo "${RUNNER_TEST_OUTER}"`, time.Minute)
	if err != nil || out != "outer\n" {
		t.Fatalf("a block with no environment of its own saw %q, %v; want %q", out, err, "outer\n")
	}
}

func TestFreePortAndLoopbackProbe(t *testing.T) {
	p, err := FreePort()
	if err != nil || p <= 0 {
		t.Fatalf("FreePort = %d, %v", p, err)
	}
	if ok, err := LoopbackAllowed(); !ok {
		t.Skipf("this host refuses a loopback listener: %v", err)
	}
}
