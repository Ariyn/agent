//go:build !unix

package harness

import "os"

func openForRead(workspace *os.Root, path string) (*os.File, error) {
	return workspace.Open(path)
}
