package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/croutoncreations/agent-library-cli/internal/cli"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if e := cli.New(cli.Options{}).ExecuteContext(ctx); e != nil {
		fmt.Fprintln(os.Stderr, "al:", e)
		var exit *cli.ExitError
		if errors.As(e, &exit) {
			os.Exit(exit.Code)
		}
		os.Exit(1)
	}
}
