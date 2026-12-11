//go:build !darwin && !dragonfly && !freebsd && !illumos && !linux && !netbsd && !openbsd && !windows

package main

import (
	"errors"
	"os"
)

func tryLockToolsFile(*os.File) (bool, error) {
	return false, errors.New("tool manifest locking is unavailable on this platform")
}
