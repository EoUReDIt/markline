//go:build windows

package ledger

import (
	"context"
	"os/exec"
	"syscall"
)

// shellCommand runs a command line through cmd.exe, passing the text exactly
// as written in config.yaml (no extra quoting by Go).
func shellCommand(ctx context.Context, line string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + line + `"`}
	return cmd
}
