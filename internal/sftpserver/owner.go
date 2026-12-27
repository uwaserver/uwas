package sftpserver

import (
	"errors"
	"os"

	"github.com/uwaserver/uwas/internal/filemanager"
)

// Seams for handing new content to the site; tests replace them.
var (
	contentOwnerFn = filemanager.NewContentOwner
	fchownFn       = func(f *os.File, uid, gid int) error { return f.Chown(uid, gid) }
	lchownFn       = func(r *os.Root, name string, uid, gid int) error { return r.Lchown(name, uid, gid) }
)

// openOwned opens rel and gives a file it creates to the site's owner, like the
// panel's file manager: UWAS runs as root, and what a client uploaded stayed
// root's, so the site's PHP could not update it or write into its directories
// (F73127). Only O_EXCL proves that this call created the file, so an existing
// one, or one put there meanwhile, never changes hands.
func openOwned(rh *os.Root, rel string, flags int) (*os.File, error) {
	if flags&os.O_CREATE == 0 {
		return rh.OpenFile(rel, flags, 0644)
	}
	f, err := rh.OpenFile(rel, flags|os.O_EXCL, 0644)
	if err != nil {
		if flags&os.O_EXCL == 0 && errors.Is(err, os.ErrExist) {
			return rh.OpenFile(rel, flags, 0644)
		}
		return nil, err
	}
	if uid, gid, ok := contentOwnerFn(rh); ok {
		_ = fchownFn(f, uid, gid)
	}
	return f, nil
}
