//go:build !windows

package harness

import "os"

func hasReparsePoint(os.FileInfo) bool { return false }
