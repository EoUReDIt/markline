//go:build !windows

package main

import "os"

// isTerminal reports whether standard input looks like a terminal.
// Pipes and files are refused. (/dev/null passes this test, but it can only
// answer "no" to a prompt.)
func isTerminal() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
