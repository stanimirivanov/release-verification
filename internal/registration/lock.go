//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package registration

import (
	"os"
	"syscall"
)

func lockWriter(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}
