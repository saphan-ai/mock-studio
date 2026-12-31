// Command mcp-mock runs the mock MCP server.
//
//	mcp-mock serve --control 127.0.0.1:9100   control surface; one MCP endpoint per scope
//	mcp-mock manifest --control 127.0.0.1:9100   print mocks.manifest.json for that address
//	mcp-mock stdio [--tools file] ...         one MCP session on stdin and stdout
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	mcpmock "github.com/saphan-ai/mock-studio/mocks/mcp"
)

const usage = "usage: mcp-mock serve --control <host:port> | manifest --control <host:port> | stdio [--tools f] [--resources f] [--prompts f] [--tool-error none|result|rpc] [--tool-latency-ms n]"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	logger := log.New(os.Stderr, "mcp-mock: ", log.LstdFlags|log.LUTC)
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(logger, os.Args[2:])
	case "manifest":
		err = manifest(os.Args[2:])
	case "stdio":
		err = stdio(logger, os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "mcp-mock:", err)
		os.Exit(1)
	}
}

func serve(logger *log.Logger, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	control := fs.String("control", "", "loopback host:port of the control surface")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *control == "" {
		return fmt.Errorf("--control <host:port> is required; for example --control 127.0.0.1:9100")
	}
	m, err := mcpmock.Start(mcpmock.Config{ControlAddr: *control, Logger: logger})
	if err != nil {
		return err
	}
	defer m.Close()
	logger.Printf("control endpoint %s", m.ControlURL())
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	return nil
}

func manifest(args []string) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	control := fs.String("control", "127.0.0.1:9100", "host:port the manifest names as its control endpoint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, err := os.Stdout.Write(mcpmock.Manifest("http://" + *control))
	return err
}

func stdio(logger *log.Logger, args []string) error {
	fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
	tools := fs.String("tools", "", "file holding the tools setting (a JSON array)")
	resources := fs.String("resources", "", "file holding the resources setting (a JSON array)")
	prompts := fs.String("prompts", "", "file holding the prompts setting (a JSON array)")
	toolError := fs.String("tool-error", "", "none, result or rpc")
	latency := fs.Int("tool-latency-ms", 0, "milliseconds every tool call waits")
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings := map[string]any{}
	for name, path := range map[string]string{"tools": *tools, "resources": *resources, "prompts": *prompts} {
		if path == "" {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		settings[name] = string(b)
	}
	if *toolError != "" {
		settings["tool_error"] = *toolError
	}
	if *latency != 0 {
		settings["tool_latency_ms"] = float64(*latency)
	}
	return mcpmock.ServeStdio(os.Stdin, os.Stdout, os.Stderr, logger, settings)
}
