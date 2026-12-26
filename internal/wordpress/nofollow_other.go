//go:build !unix

package wordpress

import "os"

// noFollowFlag is a no-op on platforms without O_NOFOLLOW.
const noFollowFlag = 0

// nonBlockFlag is a no-op on platforms without O_NONBLOCK.
const nonBlockFlag = 0

// fileOwner is unknown on platforms without numeric owners.
func fileOwner(os.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
