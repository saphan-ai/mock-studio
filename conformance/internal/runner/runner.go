// Package runner is the one place this repository runs a documented command against a mock it has just
// started: the loopback probe, a shell block, and a server held in the background in its own process
// group until a URL answers. The documentation check (cmd/docs-check) and the skill check
// (internal/skillcheck) both call it; neither starts a process group or a shell of its own.
package runner

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os/exec"
	"syscall"
	"time"
)

// LoopbackAllowed reports whether this host lets a process listen on loopback, with the error when it does not.
func LoopbackAllowed() (bool, error) {
	if _, err := FreePort(); err != nil {
		return false, err
	}
	return true, nil
}

// FreePort returns a loopback port nothing listened on a moment ago.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// killGroupWait is how long a command whose context ended is given to close its output after the kill.
const killGroupWait = 2 * time.Second

// Isolate puts cmd in a process group of its own, so the group can be signalled whole. Every process this
// repository starts for a documented block goes through it (or through IsolateContext, which calls it).
func Isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// IsolateContext is Isolate for a command made with exec.CommandContext: the end of its context kills the
// whole group, so a command that started children leaves none behind.
func IsolateContext(cmd *exec.Cmd) {
	Isolate(cmd)
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = killGroupWait
}

// Shell builds `sh -e -c script` run in dir. A nil env is the caller's own environment; a non-nil env is the
// whole environment of the block. Every line of the script must work: the status of the block is not the
// status of its last command only.
func Shell(ctx context.Context, dir string, env []string, script string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "sh", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = env
	IsolateContext(cmd)
	return cmd
}

// RunShell runs a shell block to its end within timeout. Standard output alone is the measurement a caller may
// read a value from; standard error is kept apart and is part of the text only when the block fails.
func RunShell(ctx context.Context, dir string, env []string, script string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := Shell(ctx, dir, env, script)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &outBuf, &errBuf
	if err := cmd.Run(); err != nil {
		return outBuf.String() + errBuf.String(), err
	}
	return outBuf.String(), nil
}

// Background is a command held running in its own process group.
type Background struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error // the end of the command; read after done is closed
}

// Start starts cmd in the background, in a process group of its own. The caller sets the command's directory,
// environment and output first.
func Start(cmd *exec.Cmd) (*Background, error) {
	Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b := &Background{cmd: cmd, done: make(chan struct{})}
	go func() {
		b.err = cmd.Wait()
		close(b.done)
	}()
	return b, nil
}

// Exited reports whether the command has ended, and how.
func (b *Background) Exited() (error, bool) {
	select {
	case <-b.done:
		return b.err, true
	default:
		return nil, false
	}
}

// Stop ends the whole group: SIGTERM, up to grace for the command to exit, then SIGKILL to what is left of
// the group, and a wait for the command's end. The kill is sent even when the leader has exited, because a
// child the leader started may outlive it.
func (b *Background) Stop(grace time.Duration) {
	if b == nil || b.cmd.Process == nil {
		return
	}
	pgid := -b.cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGTERM)
	select {
	case <-b.done:
	case <-time.After(grace):
	}
	_ = syscall.Kill(pgid, syscall.SIGKILL)
	<-b.done
}

// Outcome is how a wait for a URL ended.
type Outcome int

const (
	// Up: the URL answered 200.
	Up Outcome = iota
	// Ended: the command ended before the URL answered.
	Ended
	// TimedOut: the URL did not answer 200 within the wait.
	TimedOut
	// Canceled: the context ended first.
	Canceled
)

// probeTimeout bounds one request of the wait.
const probeTimeout = 2 * time.Second

// WaitUp polls url every poll until it answers 200, the command ends, the wait runs out or ctx ends. It stops
// nothing: the caller decides, with Stop.
func (b *Background) WaitUp(ctx context.Context, url string, wait, poll time.Duration) Outcome {
	deadline := time.Now().Add(wait)
	client := &http.Client{Timeout: probeTimeout}
	for {
		select {
		case <-b.done:
			return Ended
		case <-ctx.Done():
			return Canceled
		default:
		}
		if resp, err := client.Get(url); err == nil {
			_ = resp.Body.Close() // only the status line matters
			if resp.StatusCode == http.StatusOK {
				return Up
			}
		}
		if time.Now().After(deadline) {
			return TimedOut
		}
		time.Sleep(poll)
	}
}
