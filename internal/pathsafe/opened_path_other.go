//go:build !linux

package pathsafe

import "os"

// openedRealPath is unavailable here; OpenedWithin falls back to resolving
// the path by name.
func openedRealPath(*os.File) (string, bool) { return "", false }
