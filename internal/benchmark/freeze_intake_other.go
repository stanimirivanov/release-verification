//go:build !linux

package benchmark

import "errors"

func publishFreezeDirectory(staged, target string) error {
	return errors.New("publishing an intake freeze requires Linux")
}
