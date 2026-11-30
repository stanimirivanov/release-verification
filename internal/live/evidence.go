package live

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Keep immutable deliveries per pinned request. Atomic rename allows concurrent
// collectors; a later read includes both, even if the runner was retried.
func observations(root, id string, delivery []Attempt) ([]Attempt, error) {
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if len(delivery) > 0 {
		raw, err := json.Marshal(delivery)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256(raw)))
		tmp, err := os.CreateTemp(dir, ".delivery-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(raw)
		closeErr := tmp.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if err := os.Rename(tmp.Name(), path); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var attempts []Attempt
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x.json", sha256.Sum256(data)) != entry.Name() {
			return nil, fmt.Errorf("invalid retained delivery digest")
		}
		var batch []Attempt
		if err := decode(bytes.NewReader(data), &batch); err != nil {
			return nil, err
		}
		attempts = append(attempts, batch...)
	}
	return attempts, nil
}
