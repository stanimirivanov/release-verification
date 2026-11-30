// Package registration publishes consumer obligations and discovers them for a provider PR.
package registration

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type Registration struct {
	ID                string     `json:"id"`
	Owner             string     `json:"owner"`
	Consumer          string     `json:"consumer"`
	ConsumerRevision  string     `json:"consumerRevision"`
	Provider          string     `json:"provider"`
	Capability        string     `json:"capability,omitempty"`
	Target            string     `json:"target"`
	Assertion         string     `json:"assertion"`
	AssertionRevision string     `json:"assertionRevision"`
	Runner            string     `json:"runner"`
	Disclosure        Disclosure `json:"disclosure"`
}

type Disclosure struct {
	Audience []string `json:"audience"`
	Fields   []string `json:"fields"`
}

type Receipt struct {
	Registration Registration `json:"registration"`
	Revision     string       `json:"registrationRevision"`
}

var (
	name     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	repo     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*/[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	revision = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func decode(data []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON document")
	}
	return nil
}

func digest(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func preview(data []byte) (Receipt, error) {
	var r Registration
	if err := decode(data, &r); err != nil {
		return Receipt{}, err
	}
	if !name.MatchString(r.ID) || !name.MatchString(r.Owner) || !repo.MatchString(r.Consumer) || !repo.MatchString(r.Provider) {
		return Receipt{}, errors.New("registration requires an id, owner and qualified consumer and provider repositories")
	}
	if !revision.MatchString(r.ConsumerRevision) || !revision.MatchString(r.AssertionRevision) {
		return Receipt{}, errors.New("consumerRevision and assertionRevision must be immutable lowercase hex revisions (40 or 64 digits)")
	}
	if !name.MatchString(r.Target) || (r.Capability != "" && !name.MatchString(r.Capability)) || strings.TrimSpace(r.Assertion) == "" || strings.TrimSpace(r.Runner) == "" {
		return Receipt{}, errors.New("invalid target, capability, assertion or runner")
	}
	for _, list := range [][]string{r.Disclosure.Audience, r.Disclosure.Fields} {
		if len(list) == 0 {
			return Receipt{}, errors.New("disclosure requires audience and fields")
		}
		for _, v := range list {
			if strings.TrimSpace(v) == "" {
				return Receipt{}, errors.New("empty disclosure entry")
			}
		}
	}
	return Receipt{r, digest(data)}, nil
}

type submission struct {
	Document  string `json:"document"`
	Signature string `json:"signature"`
}

func publish(data []byte, store, signers string) (Receipt, error) {
	var s submission
	if err := decode(data, &s); err != nil {
		return Receipt{}, err
	}
	result, err := preview([]byte(s.Document))
	if err != nil {
		return Receipt{}, err
	}
	// OpenSSH reads the signed document from stdin and the detached signature from a file.
	sig, err := os.CreateTemp("", "rv-signature-*")
	if err != nil {
		return Receipt{}, err
	}
	defer os.Remove(sig.Name())
	_, err = sig.WriteString(s.Signature)
	closeErr := sig.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return Receipt{}, err
	}
	r := result.Registration
	principal := r.Owner + "/" + r.Consumer
	cmd := exec.Command("ssh-keygen", "-Y", "verify", "-f", signers, "-I", principal, "-n", "rv-registration-v1", "-s", sig.Name())
	cmd.Stdin = strings.NewReader(s.Document)
	if err := cmd.Run(); err != nil {
		return Receipt{}, fmt.Errorf("publisher verification for %s: %w", principal, err)
	}
	return result, save(store, result)
}

// Atomic replacement lets readers see one complete population. Serialize writers
// on a separate inode so replacing the index cannot change the lock identity.
func save(dir string, receipt Receipt) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "write.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockWriter(lock); err != nil {
		return err
	}
	index, err := load(dir)
	if err != nil {
		return err
	}
	r := receipt.Registration
	index[r.Owner+"/"+r.Consumer+"/"+r.ID] = receipt
	tmp, err := os.CreateTemp(dir, ".index-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(index)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, "index.json"))
}

func load(dir string) (map[string]Receipt, error) {
	index := map[string]Receipt{}
	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return index, nil
	}
	if err != nil {
		return nil, err
	}
	if err := decode(data, &index); err != nil {
		return nil, err
	}
	if index == nil {
		return nil, errors.New("null registration index")
	}
	return index, nil
}
