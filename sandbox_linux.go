//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// sandbox fs helpers untuk Linux: setiap komponen path dibuka dengan openat
// + O_NOFOLLOW dari fd root, sehingga penukaran symlink di antara validasi dan
// operasi (TOCTOU) tidak bisa membawa akses keluar workspace.

func rootRelPath(root, target string) (string, error) {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path di luar root")
	}
	return rel, nil
}

func openRootFd(root string) (int, error) {
	return syscall.Open(filepath.Clean(root), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
}

func openBeneath(root, target string, flags int, perm uint32) (*os.File, error) {
	rel, err := rootRelPath(root, target)
	if err != nil {
		return nil, err
	}
	rootFd, err := openRootFd(root)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(rootFd)
	if rel == "." {
		dup, derr := syscall.Dup(rootFd)
		if derr != nil {
			return nil, derr
		}
		syscall.CloseOnExec(dup)
		return os.NewFile(uintptr(dup), root), nil
	}
	cur := rootFd
	parts := strings.Split(rel, string(os.PathSeparator))
	for i, name := range parts {
		last := i == len(parts)-1
		var fd int
		var oerr error
		if last {
			fd, oerr = syscall.Openat(cur, name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, perm)
		} else {
			fd, oerr = syscall.Openat(cur, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		}
		if cur != rootFd {
			_ = syscall.Close(cur)
		}
		if oerr != nil {
			if errors.Is(oerr, syscall.ELOOP) {
				return nil, fmt.Errorf("symlink ditolak pada path (%s)", target)
			}
			return nil, oerr
		}
		cur = fd
	}
	return os.NewFile(uintptr(cur), target), nil
}

func openReadBeneath(root, target string) (*os.File, error) {
	return openBeneath(root, target, syscall.O_RDONLY, 0)
}

func openDirBeneath(root, target string) (*os.File, error) {
	return openBeneath(root, target, syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
}

// mkdirBeneath membuat direktori per komponen tanpa pernah mengikuti symlink.
func mkdirBeneath(root, target string) error {
	rel, err := rootRelPath(root, target)
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	rootFd, err := openRootFd(root)
	if err != nil {
		return err
	}
	defer syscall.Close(rootFd)
	cur := rootFd
	for _, name := range strings.Split(rel, string(os.PathSeparator)) {
		if name == "" || name == "." {
			continue
		}
		fd, oerr := syscall.Openat(cur, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if errors.Is(oerr, syscall.ENOENT) {
			if merr := syscall.Mkdirat(cur, name, 0o755); merr != nil && !errors.Is(merr, syscall.EEXIST) {
				if cur != rootFd {
					_ = syscall.Close(cur)
				}
				return merr
			}
			fd, oerr = syscall.Openat(cur, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		}
		if cur != rootFd {
			_ = syscall.Close(cur)
		}
		if oerr != nil {
			if errors.Is(oerr, syscall.ELOOP) {
				return fmt.Errorf("symlink ditolak saat membuat direktori (%s)", target)
			}
			return oerr
		}
		cur = fd
	}
	if cur != rootFd {
		_ = syscall.Close(cur)
	}
	return nil
}

// atomicWriteBeneath menulis file lewat fd direktori + renameat sehingga
// komponen path tidak bisa ditukar menjadi symlink di tengah operasi.
func atomicWriteBeneath(root, target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := mkdirBeneath(root, dir); err != nil {
		return err
	}
	dirFile, err := openDirBeneath(root, dir)
	if err != nil {
		return err
	}
	defer dirFile.Close()
	dirFd := int(dirFile.Fd())
	base := filepath.Base(target)
	mode := os.FileMode(0o644)
	if ofd, oerr := syscall.Openat(dirFd, base, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0); oerr == nil {
		var st syscall.Stat_t
		if syscall.Fstat(ofd, &st) == nil {
			mode = os.FileMode(st.Mode).Perm()
		}
		_ = syscall.Close(ofd)
	}
	for i := 0; i < 8; i++ {
		tmp := ".cfcode-" + randHex(4) + ".tmp"
		fd, oerr := syscall.Openat(dirFd, tmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
		if errors.Is(oerr, syscall.EEXIST) {
			continue
		}
		if oerr != nil {
			return oerr
		}
		f := os.NewFile(uintptr(fd), tmp)
		_, werr := f.Write(data)
		if werr == nil {
			werr = f.Chmod(mode)
		}
		if werr == nil {
			werr = f.Sync()
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(filepath.Join(dir, tmp))
			return werr
		}
		if rerr := syscall.Renameat(dirFd, tmp, dirFd, base); rerr != nil {
			_ = os.Remove(filepath.Join(dir, tmp))
			return rerr
		}
		if df, derr := os.Open(dir); derr == nil {
			_ = df.Sync()
			_ = df.Close()
		}
		return nil
	}
	return fmt.Errorf("gagal membuat file sementara")
}
