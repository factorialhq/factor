// Command scaffoldctl calls the app's API from a shell, a command per route: see internal/codegen/goapicli
package main

import (
	"context"
	"os"
	"os/signal"

	"scaffold/internal/codegen/goapicli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := goapicli.Main(ctx, os.Args[1:], goapicli.IO{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, LookupEnv: os.LookupEnv})
	stop()
	os.Exit(code)
}
