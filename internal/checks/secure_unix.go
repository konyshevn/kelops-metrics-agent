//go:build !windows

package checks

import (
	"fmt"
	"os"
	"syscall"
)

// checkSecure refuses to run a file or directory that is writable by group or others,
// or owned by another user: otherwise anyone who can plant a file would run code as the agent.
func checkSecure(path string, info os.FileInfo) error {
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("writable by group or others (mode %04o): run chmod go-w", perm)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		uid := int(st.Uid)
		if uid != 0 && uid != os.Geteuid() {
			return fmt.Errorf("owned by uid %d: must be owned by root or by the agent user", uid)
		}
	}
	return nil
}
