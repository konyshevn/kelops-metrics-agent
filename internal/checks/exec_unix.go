//go:build !windows

package checks

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// buildCommand runs the file directly (shebang), without a shell. The process gets its own group
// so that on timeout the script's child processes are killed too.
func buildCommand(ctx context.Context, path string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return cmd
}

// isRunnable: a regular file with an execute bit. Removing the bit (chmod -x) disables the metric.
func isRunnable(name string, info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
