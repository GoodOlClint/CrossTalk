package antigravity

import "golang.org/x/sys/unix"

func publishPlugin(stage, dir string, replace bool) error {
	flag := uint32(unix.RENAME_EXCL)
	if replace {
		flag = unix.RENAME_SWAP
	}
	return unix.RenamexNp(stage, dir, flag)
}
