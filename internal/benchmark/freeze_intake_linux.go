package benchmark

import (
	"os"

	"golang.org/x/sys/unix"
)

func publishFreezeDirectory(staged, target string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, target, unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "publish freeze", Old: staged, New: target, Err: err}
	}
	return nil
}
