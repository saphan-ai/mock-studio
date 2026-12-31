// Command ucp-mock runs the EMI-UCP 4.6 SMS centre mock and a few client verbs to drive it.
//
//	ucp-mock serve  [--control host:port]
//	ucp-mock call   [--control URL] METHOD PATH [JSON-BODY]
//	ucp-mock set    [--control URL] --run RUN_ID [--reject-submit CODE] [--latency-ms N] [--delivery-notification MODE]
//	ucp-mock send   --server host:port --op 51|60|31 [--to ADC] [--from OADC] [--text TEXT] [--password PW] [--trn N]
//	ucp-mock events [--control URL] [--run RUN_ID] [--for DURATION]
//
// serve prints one line, "control=<url>", once the control endpoint is up, logs to standard error
// and serves until it is interrupted. The other verbs print what they got and exit 0 when the
// exchange completed, 1 when it did not, 2 on a usage error.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	ucpmock "github.com/saphan-ai/mock-studio/mocks/ucp"
)

const usage = "usage: ucp-mock serve|call|set|send|events [flags]"

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "serve" {
		os.Exit(serve(os.Args[2:]))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func serve(args []string) int {
	fs := newFlags("serve", os.Stderr)
	control := fs.String("control", "127.0.0.1:9101", "listen address of the control endpoint (loopback only)")
	if fs.Parse(args) != nil {
		return 2
	}
	m, err := ucpmock.Start(ucpmock.Config{ControlAddr: *control, Log: os.Stderr})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ucp-mock:", err)
		return 1
	}
	defer m.Close()
	fmt.Println("control=" + m.ControlURL())
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	return 0
}
