//go:build windows

package checks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func buildCommand(ctx context.Context, path string) *exec.Cmd {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ps1":
		return exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path)
	case ".bat", ".cmd":
		return exec.CommandContext(ctx, "cmd.exe", "/C", path)
	default:
		return exec.CommandContext(ctx, path)
	}
}

// isRunnable: files with the extensions .ps1, .bat, .cmd, .exe.
func isRunnable(name string, info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ps1", ".bat", ".cmd", ".exe":
		return true
	}
	return false
}
