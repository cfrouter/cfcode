//go:build !linux

package main

import (
	"os"
	"path/filepath"
)

// Fallback non-Linux (macOS/Windows/Android tanpa syscall.Openat di stdlib):
// tetap memakai operasi path biasa setelah resolvePath. Perlindungan TOCTOU
// penuh hanya tersedia di build Linux.

func openReadBeneath(root, target string) (*os.File, error) {
	return os.Open(target)
}

func openDirBeneath(root, target string) (*os.File, error) {
	return os.Open(target)
}

func atomicWriteBeneath(root, target string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return atomicWrite(target, data)
}

var _ = filepath.Separator
