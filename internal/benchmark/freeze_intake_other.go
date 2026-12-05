//go:build !linux

package benchmark

import "fmt"

func publishBenchmarkDirectory(staged, target, kind string) error {
	return fmt.Errorf("publishing an intake %s requires Linux", kind)
}
