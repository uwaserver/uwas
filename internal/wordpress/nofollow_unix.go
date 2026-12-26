//go:build unix

package wordpress

import (
	"os"
	"syscall"
)

// noFollowFlag is OR-ed into open(2) flags so the kernel refuses to write
// through a final-component symlink planted in a tenant's document root.
const noFollowFlag = syscall.O_NOFOLLOW

// nonBlockFlag keeps open(2) from blocking on a FIFO planted in a docroot.
const nonBlockFlag = syscall.O_NONBLOCK

// fileOwner reports the owner of a file.
func fileOwner(info os.FileInfo) (uid, gid int, ok bool) {
	st, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}
