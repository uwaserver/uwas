package siteuser

import (
	"fmt"
	"path/filepath"
)

// ReclaimWebDir gives webDir back to the SFTP account of its site, if it has
// one, and returns the account's name. It is for after the files were handed to
// the web account, which took the site user's write access; PHP keeps its own
// through the group, as when the account was created.
func ReclaimWebDir(webDir string) (string, error) {
	dir, err := filepath.Abs(webDir)
	if err != nil {
		return "", err
	}
	for _, u := range ListUsers() {
		if u.WebDir != dir {
			continue
		}
		if err := shareWebDir(dir, u.Username, webGroup()); err != nil {
			return "", err
		}
		return u.Username, nil
	}
	return "", nil
}

// shareWebDir makes username the owner of everything in webDir and keeps it
// writable for the web account, a member of group.
func shareWebDir(webDir, username, group string) error {
	if err := keepWebWritable(webDir); err != nil {
		return fmt.Errorf("keep %s writable for PHP: %w", webDir, err)
	}
	if err := chownRecursive(webDir, username, group); err != nil {
		return fmt.Errorf("chown -R %s %s:%s: %w", webDir, username, group, err)
	}
	if err := chmodDir(webDir, "775"); err != nil {
		return fmt.Errorf("chmod %s 775: %w", webDir, err)
	}
	return keepWPConfigWebReadable(webDir)
}
