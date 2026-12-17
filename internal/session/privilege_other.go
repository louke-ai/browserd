//go:build !windows

package session

import (
	"os"
)

// IsProcessElevated returns true if process is running as root on Unix.
func IsProcessElevated() bool {
	return os.Geteuid() == 0
}
