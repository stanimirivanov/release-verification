package registration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
)

// A single atomic file contains both the acknowledged publications and the
// information needed to reconstruct the active population and retired heads.
type history struct {
	Version      int         `json:"version"`
	Publications [][]Receipt `json:"publications"`
}

func (h history) current() map[string]Receipt {
	current := make(map[string]Receipt)
	for _, batch := range h.Publications {
		for _, item := range batch {
			current[item.Identity()] = item
		}
	}
	return current
}

func load(dir string) (history, error) {
	h := history{Version: 2}
	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return history{}, err
	}
	var format struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &format); err != nil {
		return history{}, err
	}
	if format.Version == 2 {
		if err := decode(data, &h); err != nil {
			return history{}, err
		}
		return h, nil
	}
	// PR-1 stored only the currently acknowledged receipt per identity.
	var old map[string]Receipt
	if err := decode(data, &old); err != nil {
		return history{}, err
	}
	if old == nil {
		return history{}, errors.New("null registration index")
	}
	keys := make([]string, 0, len(old))
	for k := range old {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Publications = append(h.Publications, []Receipt{old[k]})
	}
	return h, nil
}

func save(dir string, p publication, verify func(string) error) ([]Receipt, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "write.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := lockWriter(lock); err != nil {
		return nil, err
	}
	h, err := load(dir)
	if err != nil {
		return nil, err
	}
	for _, accepted := range h.Publications {
		if len(accepted) > 0 && accepted[0].Revision == p.Revision {
			return accepted, nil
		}
	}
	current := h.current()
	for _, next := range p.Changes {
		prev := current[next.Identity()]
		// A handoff authorizes exactly one registration transfer.
		if len(p.Changes) > 1 && prev.Revision != "" && prev.Registration.Owner != next.Registration.Owner {
			return nil, errors.New("publish each ownership handoff separately")
		}
		if err := validateTransition(next, prev, verify); err != nil {
			return nil, err
		}
	}
	h.Publications = append(h.Publications, p.Changes)
	tmp, err := os.CreateTemp(dir, ".index-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(h)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "index.json")); err != nil {
		return nil, err
	}
	return p.Changes, nil
}
