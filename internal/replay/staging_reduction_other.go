//go:build !linux

package replay

import "errors"

func publishReductionDirectory(staged, target string) error {
	return errors.New("publishing staging reduction evidence requires Linux")
}
