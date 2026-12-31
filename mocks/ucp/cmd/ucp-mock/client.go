package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/saphan-ai/mock-studio/mocks/ucp/ucpmsg"
)

const (
	defaultControl = "http://127.0.0.1:9101"
	clientTimeout  = 5 * time.Second
	// Positions of the data fields the send verb fills, numbered as the EMI-UCP specification numbers them.
	fieldAdC, fieldOAdC, fieldMT, fieldMsg = 1, 2, 19, 21
	fieldSessionType, fieldPassword        = 4, 5
	sessionFields, submitFields            = 12, 21
	sessionOpen                            = "1"
	messageAlpha                           = "3"
)

func newFlags(name string, errOut io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	return fs
}

// run dispatches the client verbs and returns the exit code.
func run(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, usage)
		return 2
	}
	switch args[0] {
	case "call":
		return call(args[1:], out, errOut)
	case "set":
		return set(args[1:], out, errOut)
	case "send":
		return send(args[1:], out, errOut)
	case "events":
		return events(args[1:], out, errOut)
	}
	fmt.Fprintln(errOut, usage)
	return 2
}

func httpDo(method, url string, body []byte) (int, []byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: clientTimeout}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }() // read in full below
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, b, err
}

func call(args []string, out, errOut io.Writer) int {
	fs := newFlags("call", errOut)
	control := fs.String("control", defaultControl, "control URL")
	if fs.Parse(args) != nil || fs.NArg() < 2 || fs.NArg() > 3 {
		fmt.Fprintln(errOut, "usage: ucp-mock call [--control URL] METHOD PATH [JSON-BODY]")
		return 2
	}
	var body []byte
	if fs.NArg() == 3 {
		body = []byte(fs.Arg(2))
	}
	status, b, err := httpDo(fs.Arg(0), strings.TrimRight(*control, "/")+fs.Arg(1), body)
	if err != nil {
		fmt.Fprintln(errOut, "ucp-mock: call failed:", err)
		return 1
	}
	fmt.Fprintf(out, "HTTP %d\n%s", status, b)
	if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		fmt.Fprintln(out)
	}
	return 0
}

func set(args []string, out, errOut io.Writer) int {
	fs := newFlags("set", errOut)
	control := fs.String("control", defaultControl, "control URL")
	run := fs.String("run", "", "run id (required)")
	fs.String("reject-submit", "", "reject_submit setting: none, or the error code every submission is refused with")
	fs.Int("latency-ms", 0, "latency_ms setting")
	fs.String("delivery-notification", "", "delivery_notification setting: off, delivered or not-delivered")
	if fs.Parse(args) != nil || *run == "" {
		fmt.Fprintln(errOut, "usage: ucp-mock set [--control URL] --run RUN_ID [setting flags]; at least one setting flag")
		return 2
	}
	doc := map[string]any{}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "control" || f.Name == "run" {
			return
		}
		doc[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.(flag.Getter).Get()
	})
	if len(doc) == 0 {
		fmt.Fprintln(errOut, "ucp-mock: set: no setting flag was given")
		return 2
	}
	body, err := json.Marshal(doc)
	if err != nil {
		fmt.Fprintln(errOut, "ucp-mock:", err)
		return 1
	}
	status, b, err := httpDo(http.MethodPut, strings.TrimRight(*control, "/")+"/_mock/v1/scopes/"+*run+"/settings", body)
	if err != nil {
		fmt.Fprintln(errOut, "ucp-mock: set failed:", err)
		return 1
	}
	fmt.Fprintf(out, "HTTP %d\n%s", status, b)
	return 0
}

// send builds one operation, sends it and prints the answer, then any frame that follows within a moment.
func send(args []string, out, errOut io.Writer) int {
	fs := newFlags("send", errOut)
	server := fs.String("server", "", "host:port of a scope's listener (required)")
	op := fs.Int("op", ucpmsg.OpSubmit, "operation: 51 submit, 60 open a session, 31 alert")
	to := fs.String("to", "0000000001", "recipient address code (operations 51 and 31)")
	from := fs.String("from", "0000000002", "originator address code")
	text := fs.String("text", "hello", "message text (operation 51)")
	password := fs.String("password", "", "password (operation 60)")
	trn := fs.Int("trn", 1, "transaction number, 0 to 99")
	if fs.Parse(args) != nil || *server == "" || *trn < 0 || *trn > ucpmsg.MaxTRN {
		fmt.Fprintln(errOut, "usage: ucp-mock send --server host:port [--op 51|60|31] [--to ADC] [--from OADC] [--text TEXT] [--password PW] [--trn 0..99]")
		return 2
	}
	msg := ucpmsg.Message{TRN: *trn, Kind: ucpmsg.Operation, Op: *op}
	switch *op {
	case ucpmsg.OpSubmit:
		msg.Fields = make([]string, submitFields)
		msg.Fields[fieldAdC-1], msg.Fields[fieldOAdC-1] = *to, *from
		msg.Fields[fieldMT-1], msg.Fields[fieldMsg-1] = messageAlpha, ucpmsg.EncodeText(*text)
	case ucpmsg.OpSession:
		msg.Fields = make([]string, sessionFields)
		msg.Fields[0], msg.Fields[fieldSessionType-1], msg.Fields[fieldPassword-1] = *from, sessionOpen, ucpmsg.EncodeText(*password)
	case ucpmsg.OpAlert:
		msg.Fields = []string{*to, "0539"}
	default:
		fmt.Fprintf(errOut, "ucp-mock: send: operation %d is not 51, 60 or 31\n", *op)
		return 2
	}
	c, err := net.DialTimeout("tcp", *server, clientTimeout)
	if err != nil {
		fmt.Fprintln(out, "no connection:", err)
		return 1
	}
	defer func() { _ = c.Close() }() // one exchange
	br := bufio.NewReader(c)
	if err := c.SetDeadline(time.Now().Add(clientTimeout)); err != nil {
		fmt.Fprintln(errOut, "ucp-mock:", err)
		return 1
	}
	if err := ucpmsg.WriteFrame(c, msg); err != nil {
		fmt.Fprintln(out, "send failed:", err)
		return 1
	}
	if !printFrame(br, out) {
		return 1
	}
	// A delivery notification follows an accepted submission when the run asks for one.
	_ = c.SetReadDeadline(time.Now().Add(notificationWait)) // a failed deadline only means a longer wait
	printFrame(br, out)
	return 0
}

const notificationWait = 300 * time.Millisecond

func printFrame(br *bufio.Reader, out io.Writer) bool {
	f, err := ucpmsg.ReadFrame(br)
	if err != nil {
		if !isTimeout(err) {
			fmt.Fprintln(out, "no answer:", err)
		}
		return false
	}
	m, err := ucpmsg.Unpack(f)
	if err != nil {
		fmt.Fprintln(out, "undecodable answer:", err)
		return false
	}
	fmt.Fprintf(out, "%c op=%02d trn=%02d fields=%q\n", m.Kind, m.Op, m.TRN, m.Fields)
	return true
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func events(args []string, out, errOut io.Writer) int {
	fs := newFlags("events", errOut)
	control := fs.String("control", defaultControl, "control URL")
	runID := fs.String("run", "", "only this run's events")
	dur := fs.Duration("for", 2*time.Second, "how long to listen")
	if fs.Parse(args) != nil {
		return 2
	}
	url := strings.TrimRight(*control, "/") + "/_mock/v1/events"
	if *runID != "" {
		url += "?run_id=" + *runID
	}
	ctx, cancel := context.WithTimeout(context.Background(), *dur)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		fmt.Fprintln(errOut, "ucp-mock:", err)
		return 2
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(errOut, "ucp-mock: events failed:", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }() // the stream is read until the deadline
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		if line, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			fmt.Fprintln(out, line)
		}
	}
	return 0 // the deadline ends the read; that is the normal end of listening
}
