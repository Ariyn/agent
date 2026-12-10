//go:build unix

package harness

import (
	"os"
	"syscall"
)

func openForRead(workspace *os.Root, path string) (*os.File, error) {
	// A path replaced with a FIFO after Stat must not block the run.
	return workspace.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
