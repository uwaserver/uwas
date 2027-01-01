//go:build unix

package siteuser

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// webUID is the uid of the account webGroup takes the group of, -1 without one.
func webUID() int {
	data, err := osReadFileFn(passwdPath)
	if err != nil {
		return -1
	}
	uids := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Split(line, ":"); len(f) >= 4 {
			uids[f[0]] = f[2]
		}
	}
	for _, name := range []string{"www-data", "nginx", "apache", "http"} {
		if uid, err := strconv.Atoi(uids[name]); err == nil && uid > 0 {
			return uid
		}
	}
	return -1
}

// keepWebWritable gives the group of everything the web account owns in webDir
// the rights the owner has. The site user becomes the owner next, and PHP, left
// with the group's rights, could no longer store uploads or update plugins.
// What PHP did not own stays as it is, and so does wp-config.php, which
// keepWPConfigWebReadable handles. Each entry is opened without following a
// link and changed through the open file: the tenant can swap entries while root
// runs this.
func keepWebWritable(webDir string) error {
	uid := webUID()
	if uid < 0 {
		return nil
	}
	root, err := os.OpenRoot(webDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var first error
	_ = filepath.WalkDir(webDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || (!d.IsDir() && !d.Type().IsRegular()) || d.Name() == "wp-config.php" {
			return nil // gone meanwhile, a link or a device
		}
		rel, err := filepath.Rel(webDir, path)
		if err != nil {
			return nil
		}
		if err := shareWithGroup(root, rel, uid); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
		return nil
	})
	return first
}

func shareWithGroup(root *os.Root, rel string, uid int) error {
	info, err := root.Lstat(rel)
	if err != nil || !ownedBy(info, uid) {
		return err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|noFollowFlag|noBlockFlag, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if info, err = f.Stat(); err != nil || !ownedBy(info, uid) || (!info.IsDir() && !info.Mode().IsRegular()) {
		return err
	}
	perm := info.Mode().Perm()
	if want := perm | (perm&0o700)>>3; want != perm {
		return f.Chmod(want | info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky))
	}
	return nil
}

func ownedBy(info os.FileInfo, uid int) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == uid
}
