// Command mocks-skillcheck refuses a mock's SKILL.md that tells an agent something its mock does not do.
// Run it with -h for the rules and the exit codes; the rules are in spec/SKILL_RULES_V1.md.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/saphan-ai/mock-studio/conformance/internal/skillcheck"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := skillcheck.Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
