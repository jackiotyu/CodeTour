package main

import (
	"os"

	"github.com/codetour/codetour/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
