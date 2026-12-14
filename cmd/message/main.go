// Command message runs a command and reports the outcome to WeCom (企业微信)
// and/or Feishu (飞书) group robots once the command finishes.
//
// The implementation lives in the importable package
// github.com/taylor840326/message; this file only wires the process up to it so
// the same behaviour can be reused as a library.
package main

import (
	"io"
	"os"

	"github.com/taylor840326/message"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run keeps the CLI testable: the test passes buffers instead of the real
// process stdio.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return message.Main(args, stdin, stdout, stderr)
}
