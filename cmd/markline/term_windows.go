//go:build windows

package main

import (
	"os"
	"syscall"
)

// isTerminal reports whether standard input is a real console window.
// GetConsoleMode fails for pipes, files and NUL.
func isTerminal() bool {
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(os.Stdin.Fd()), &mode) == nil
}
