//go:build windows

package checks

import "os"

// On Windows access is configured through the directory ACL; the agent does not check it.
func checkSecure(path string, info os.FileInfo) error { return nil }
