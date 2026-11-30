//go:build !(linux || darwin || dragonfly || freebsd || netbsd || openbsd)

package registration

import (
	"errors"
	"os"
)

func lockWriter(*os.File) error {
	return errors.New("registration publication requires a registry host with flock support")
}
