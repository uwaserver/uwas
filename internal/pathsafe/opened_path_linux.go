//go:build linux

package pathsafe

import (
	"os"
	"strconv"
	"strings"
)

// openedRealPath returns the path the kernel holds for the open file f, from
// /proc/self/fd. It names the file actually opened, whatever the path used to
// open it now points at. ok is false when /proc is unavailable or the file has
// been unlinked (the kernel appends " (deleted)").
func openedRealPath(f *os.File) (string, bool) {
	rc, err := f.SyscallConn()
	if err != nil {
		return "", false
	}
	var (
		real    string
		readErr error = os.ErrInvalid
	)
	if err := rc.Control(func(fd uintptr) {
		real, readErr = os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
	}); err != nil || readErr != nil {
		return "", false
	}
	if !strings.HasPrefix(real, "/") || strings.HasSuffix(real, " (deleted)") {
		return "", false
	}
	return real, true
}
