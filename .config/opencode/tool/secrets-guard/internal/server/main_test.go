package server

import (
	"fmt"
	"os"
	"testing"
)

// TestMain repoints TMPDIR at a short /tmp dir: macOS sockaddr_un.sun_path
// caps unix socket paths at 104 bytes and the default per-user temp dir plus
// long subtest names overflows it (bind: invalid argument).
func TestMain(m *testing.M) {
	base, err := os.MkdirTemp("/tmp", "sgd")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot create short temp base:", err)
		os.Exit(1)
	}
	os.Setenv("TMPDIR", base)
	code := m.Run()
	os.RemoveAll(base)
	os.Exit(code)
}
