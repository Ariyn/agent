package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadFileRejectsInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "large.txt"), make([]byte, maxFileBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "binary"), []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, test := range []struct {
		name      string
		arguments string
		want      string
	}{
		{"wrong type", `{"path":42}`, "one non-empty string argument"},
		{"extra field", `{"path":"x","extra":"y"}`, "one non-empty string argument"},
		{"absolute path", `{"path":"/outside"}`, "relative and stay within"},
		{"parent traversal", `{"path":"../outside"}`, "relative and stay within"},
		{"missing file", `{"path":"missing"}`, "file not found"},
		{"directory", `{"path":"."}`, "regular file"},
		{"file too large", `{"path":"large.txt"}`, "byte limit"},
		{"invalid UTF-8", `{"path":"binary"}`, "valid UTF-8"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := readFile(root, test.arguments)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}

func TestReadFileRejectsSymlinkOutsideWorkspace(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "workspace")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside.txt", filepath.Join(dir, "link.txt")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	output, err := readFile(root, `{"path":"link.txt"}`)
	if err == nil || output != nil {
		t.Fatal("read a file outside the workspace through a symlink")
	}
}
