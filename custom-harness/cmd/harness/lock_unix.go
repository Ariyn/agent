//go:build unix

package main

import (
	"crypto/sha256"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
)

// Keep the inode after unlock so contenders never lock different files.
func lockJob(db, id string) (func(), error) {
	path, err := filepath.EvalSymlinks(db)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(fmt.Sprintf("%s.%x.lock", path, sha256.Sum256([]byte(id))), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock job (already running or unavailable): %w", err)
	}
	return func() { f.Close() }, nil
}
