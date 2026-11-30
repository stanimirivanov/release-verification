//go:build !(linux || darwin || dragonfly || freebsd || netbsd || openbsd)

package filestate

import (
	"errors"
	"os"
)

func exclusive(*os.File) error {
	return errors.New("registration publication requires a registry host with flock support")
}
