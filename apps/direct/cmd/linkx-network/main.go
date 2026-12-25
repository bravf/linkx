package main

import (
	"context"
	"linkx.local/direct/internal/adapter"
	"os"
)

func session(ctx context.Context, args []string) error {
	return adapter.RunContext(ctx, args, adapter.Create)
}
func main() {
	if serviceMain(os.Args[1:]) != nil {
		os.Exit(1)
	}
}
