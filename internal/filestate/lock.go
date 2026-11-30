//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package filestate

import (
	"os"
	"syscall"
)

func exclusive(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}
