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
	Registration  Registration `json:"registration"`
	Revision      string       `json:"registrationRevision"`
	OriginalOwner string       `json:"originalOwner,omitempty"`
	Retired       bool         `json:"retired,omitempty"`
	Predecessor   string       `json:"predecessor,omitempty"`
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

func (r Registration) validate() error {
	if !name.MatchString(r.ID) || !name.MatchString(r.Owner) || !repo.MatchString(r.Consumer) || !repo.MatchString(r.Provider) {
		return errors.New("registration requires an id, owner and qualified consumer and provider repositories")
	}
	if !revision.MatchString(r.ConsumerRevision) || !revision.MatchString(r.AssertionRevision) {
		return errors.New("consumerRevision and assertionRevision must be immutable lowercase hex revisions (40 or 64 digits)")
	}
	if !name.MatchString(r.Target) || (r.Capability != "" && !name.MatchString(r.Capability)) || strings.TrimSpace(r.Assertion) == "" || strings.TrimSpace(r.Runner) == "" {
		return errors.New("invalid target, capability, assertion or runner")
	}
	for _, list := range [][]string{r.Disclosure.Audience, r.Disclosure.Fields} {
		if len(list) == 0 {
			return errors.New("disclosure requires audience and fields")
		}
		for _, v := range list {
			if strings.TrimSpace(v) == "" {
				return errors.New("empty disclosure entry")
			}
		}
	}
	return nil
}

type submission struct {
	Document  string `json:"document"`
	Signature string `json:"signature"`
}

func publish(data []byte, store, signers string) (any, error) {
	var s submission
	if err := decode(data, &s); err != nil {
		return nil, err
	}
	publication, err := parsePublication([]byte(s.Document))
	if err != nil {
		return nil, err
	}
	// OpenSSH reads the signed document from stdin and the detached signature from a file.
	sig, err := os.CreateTemp("", "rv-signature-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(sig.Name())
	_, err = sig.WriteString(s.Signature)
	closeErr := sig.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return nil, err
	}
	verify := func(principal string) error {
		cmd := exec.Command("ssh-keygen", "-Y", "verify", "-f", signers, "-I", principal, "-n", "rv-registration-v1", "-s", sig.Name())
		cmd.Stdin = strings.NewReader(s.Document)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("publisher verification for %s: %w", principal, err)
		}
		return nil
	}
	verified := make(map[string]bool)
	for _, r := range publication.Changes {
		principal := r.Registration.Owner + "/" + r.Registration.Consumer
		if !verified[principal] {
			if err := verify(principal); err != nil {
				return nil, err
			}
			verified[principal] = true
		}
	}
	publication.Changes, err = save(store, publication, verify)
	if err != nil {
		return nil, err
	}
	return publication.receipt(), nil
}
