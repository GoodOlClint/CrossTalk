//go:build linux

package antigravity

import "golang.org/x/sys/unix"

func publishPlugin(stage, dir string, replace bool) error {
	flag := uint(unix.RENAME_NOREPLACE)
	if replace {
		flag = unix.RENAME_EXCHANGE
	}
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dir, flag)
}
