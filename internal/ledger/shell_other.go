//go:build !windows

package ledger

import (
	"context"
	"os/exec"
)

// shellCommand runs a command line through sh (Linux, macOS, WSL).
func shellCommand(ctx context.Context, line string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", line)
}
