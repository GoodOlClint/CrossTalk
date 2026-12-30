package antigravity

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestScratchFSRejectsSymlinksAndFIFOs(t *testing.T) {
	base := t.TempDir()

	// Symlink at artifactsDir must be refused.
	realArt := filepath.Join(base, "real-art")
	if err := os.MkdirAll(realArt, 0700); err != nil {
		t.Fatal(err)
	}
	linkArt := filepath.Join(base, "link-art")
	if err := os.Symlink(realArt, linkArt); err != nil {
		t.Fatal(err)
	}
	if fd, err := openScratchDir(linkArt); err == nil {
		unix.Close(fd)
		t.Fatal("openScratchDir accepted symlinked artifactsDir")
	}

	// Symlink at <artifactsDir>/scratch must be refused.
	artWithLinkedScratch := filepath.Join(base, "art-linked-scratch")
	if err := os.MkdirAll(artWithLinkedScratch, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(artWithLinkedScratch, "scratch")); err != nil {
		t.Fatal(err)
	}
	if fd, err := openScratchDir(artWithLinkedScratch); err == nil {
		unix.Close(fd)
		t.Fatal("openScratchDir accepted symlinked scratch directory")
	}

	// Valid scratch directory anchored by fd.
	art := filepath.Join(base, "valid-art")
	if err := os.MkdirAll(art, 0700); err != nil {
		t.Fatal(err)
	}
	dirFD, err := openScratchDir(art)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dirFD)
	scratchPath := filepath.Join(art, "scratch")

	// Symlinked target file must be refused for stat, read, write, and lock.
	outside := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(scratchPath, wakeFileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := statRegularFileAt(dirFD, wakeFileName); err == nil {
		t.Fatal("statRegularFileAt accepted symlink")
	}
	if _, err := readRegularFileAt(dirFD, wakeFileName, maxScratchFileBytes); err == nil {
		t.Fatal("readRegularFileAt accepted symlink")
	}
	if err := writeFileAtomicAt(dirFD, wakeFileName, []byte("x")); err == nil {
		t.Fatal("writeFileAtomicAt overwrote symlink")
	}
	if err := os.Symlink(outside, filepath.Join(scratchPath, waitLockName)); err != nil {
		t.Fatal(err)
	}
	if fd, err := openLockFileAt(dirFD, waitLockName); err == nil {
		unix.Close(fd)
		t.Fatal("openLockFileAt accepted symlink")
	}
	_ = os.Remove(filepath.Join(scratchPath, wakeFileName))
	_ = os.Remove(filepath.Join(scratchPath, waitLockName))

	// Named pipes (FIFOs) at any scratch artifact must fail immediately without blocking.
	for _, name := range []string{wakeFileName, waitStateName, waitRunName, waitNudgeName, waitLockName} {
		p := filepath.Join(scratchPath, name)
		if err := unix.Mkfifo(p, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readRegularFileAt(dirFD, name, maxScratchFileBytes); !errors.Is(err, errNotRegularFile) {
			t.Fatalf("readRegularFileAt(%s FIFO) = %v, want errNotRegularFile", name, err)
		}
		if _, err := statRegularFileAt(dirFD, name); !errors.Is(err, errNotRegularFile) {
			t.Fatalf("statRegularFileAt(%s FIFO) = %v, want errNotRegularFile", name, err)
		}
		if err := writeFileAtomicAt(dirFD, name, []byte("x")); !errors.Is(err, errNotRegularFile) {
			t.Fatalf("writeFileAtomicAt(%s FIFO) = %v, want errNotRegularFile", name, err)
		}
		if fd, err := openLockFileAt(dirFD, name); !errors.Is(err, errNotRegularFile) {
			if err == nil {
				unix.Close(fd)
			}
			t.Fatalf("openLockFileAt(%s FIFO) = %v, want errNotRegularFile", name, err)
		}
		_ = os.Remove(p)
	}

	// Oversized regular file must be rejected cleanly.
	big := bytes.Repeat([]byte("a"), maxScratchFileBytes+1)
	if err := writeFileAtomicAt(dirFD, wakeFileName, big); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegularFileAt(dirFD, wakeFileName, maxScratchFileBytes); !errors.Is(err, errFileTooLarge) {
		t.Fatalf("readRegularFileAt(oversized) = %v, want errFileTooLarge", err)
	}

	// Subdirectory in place of wake file must be rejected.
	_ = os.Remove(filepath.Join(scratchPath, wakeFileName))
	if err := os.Mkdir(filepath.Join(scratchPath, wakeFileName), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomicAt(dirFD, wakeFileName, []byte("x")); !errors.Is(err, errNotRegularFile) {
		t.Fatalf("writeFileAtomicAt(dir) = %v, want errNotRegularFile", err)
	}
}
