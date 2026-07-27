package main

import (
	"os"

	"github.com/iluxav/pmup/internal/cli"
)

// Stamped by GoReleaser: -X main.version=... -X main.commit=...
var (
	version = "dev"
	commit  = ""
)

func main() {
	v := version
	if commit != "" {
		v += " (" + commit + ")"
	}
	os.Exit(cli.Main(os.Args[1:], v))
}
