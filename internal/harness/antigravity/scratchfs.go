package antigravity

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var (
	errNotRegularFile = errors.New("not a regular file")
	errFileTooLarge   = errors.New("scratch file exceeds size limit")
	errUnsafeDir      = errors.New("unsafe scratch directory")
)

type fileStat struct {
	modSec  int64
	modNsec int64
	size    int64
	ino     uint64
}

func safeScratchName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, '/') && !strings.ContainsRune(name, 0)
}

// openScratchDir opens <artifactsDir>/scratch anchored by directory file
// descriptors so symlink traversal and directory swaps cannot redirect reads
// or writes. Caller must close the returned fd.
func openScratchDir(artifactsDir string) (int, error) {
	if !filepath.IsAbs(artifactsDir) || filepath.Clean(artifactsDir) != artifactsDir {
		return -1, errUnsafeDir
	}
	artFD, err := unix.Open(artifactsDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer unix.Close(artFD)
	var st unix.Stat_t
	if err := unix.Fstat(artFD, &st); err != nil {
		return -1, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() {
		return -1, errUnsafeDir
	}
	if err := unix.Mkdirat(artFD, "scratch", 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, err
	}
	scratchFD, err := unix.Openat(artFD, "scratch", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st2 unix.Stat_t
	if err := unix.Fstat(scratchFD, &st2); err != nil {
		unix.Close(scratchFD)
		return -1, err
	}
	if st2.Mode&unix.S_IFMT != unix.S_IFDIR || int(st2.Uid) != os.Geteuid() {
		unix.Close(scratchFD)
		return -1, errUnsafeDir
	}
	return scratchFD, nil
}

func statRegularFileAt(dirFD int, name string) (fileStat, error) {
	if !safeScratchName(name) {
		return fileStat{}, errNotRegularFile
	}
	var st unix.Stat_t
	if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileStat{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fileStat{}, errNotRegularFile
	}
	sec, nsec := st.Mtim.Unix()
	return fileStat{modSec: sec, modNsec: nsec, size: st.Size, ino: st.Ino}, nil
}

func readRegularFileAt(dirFD int, name string, maxBytes int64) ([]byte, error) {
	if !safeScratchName(name) {
		return nil, errNotRegularFile
	}
	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errNotRegularFile
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errFileTooLarge
	}
	return data, nil
}

func writeFileAtomicAt(dirFD int, name string, data []byte) error {
	if !safeScratchName(name) {
		return errNotRegularFile
	}
	var st unix.Stat_t
	if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		if st.Mode&unix.S_IFMT != unix.S_IFREG {
			return errNotRegularFile
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return err
	}

	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	tmp := name + ".tmp-" + hex.EncodeToString(raw[:])
	fd, err := unix.Openat(dirFD, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = unix.Unlinkat(dirFD, tmp, 0)
		return err
	}
	if err := unix.Renameat(dirFD, tmp, dirFD, name); err != nil {
		_ = unix.Unlinkat(dirFD, tmp, 0)
		return err
	}
	return nil
}

// openLockFileAt opens a regular lock file inside dirFD without following
// symlinks or blocking on special files, and acquires a non-blocking exclusive
// flock. Caller must close the returned fd to release the lock.
func openLockFileAt(dirFD int, name string) (int, error) {
	if !safeScratchName(name) {
		return -1, errNotRegularFile
	}
	fd, err := unix.Openat(dirFD, name, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return -1, errNotRegularFile
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
