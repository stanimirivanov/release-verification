package registration

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

type change struct {
	Registration  Registration `json:"registration"`
	Predecessor   string       `json:"predecessor,omitempty"`
	Retire        bool         `json:"retire,omitempty"`
	OriginalOwner string       `json:"originalOwner,omitempty"`
}

type publication struct {
	Revision string    `json:"publicationRevision"`
	Changes  []Receipt `json:"changes"`
	legacy   bool
}

func (p publication) receipt() any {
	if p.legacy {
		return p.Changes[0]
	}
	return p
}

func (r Receipt) Identity() string {
	owner := r.OriginalOwner
	if owner == "" {
		owner = r.Registration.Owner
	}
	return owner + "/" + r.Registration.Consumer + "/" + r.Registration.ID
}

func parsePublication(data []byte) (publication, error) {
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(data, &shape); err != nil {
		return publication{}, err
	}
	var batch struct {
		Changes []change `json:"changes"`
	}
	_, linked := shape["changes"]
	if linked {
		if err := decode(data, &batch); err != nil {
			return publication{}, err
		}
	} else {
		var first change
		if err := decode(data, &first.Registration); err != nil {
			return publication{}, err
		}
		batch.Changes = []change{first}
	}
	if len(batch.Changes) == 0 {
		return publication{}, errors.New("empty publication")
	}
	p := publication{Revision: digest(data), legacy: !linked}
	seen := make(map[string]bool)
	for _, c := range batch.Changes {
		r := c.Registration
		if err := r.validate(); err != nil {
			return publication{}, err
		}
		if c.Predecessor != "" && (len(c.Predecessor) != 64 || !revision.MatchString(c.Predecessor)) {
			return publication{}, errors.New("predecessor must be a registration revision (SHA-256)")
		}
		if c.OriginalOwner != "" && !name.MatchString(c.OriginalOwner) {
			return publication{}, errors.New("invalid original owner")
		}
		if r.Owner != batch.Changes[0].Registration.Owner {
			return publication{}, errors.New("linked changes require one owner")
		}
		item := Receipt{Registration: r, Revision: p.Revision, Retired: c.Retire, OriginalOwner: c.OriginalOwner, Predecessor: c.Predecessor}
		if seen[item.Identity()] {
			return publication{}, fmt.Errorf("duplicate registration %s", item.Identity())
		}
		seen[item.Identity()] = true
		p.Changes = append(p.Changes, item)
	}
	return p, nil
}

// validateTransition runs against the current population under the writer lock.
func validateTransition(next, current Receipt, verify func(string) error) error {
	if next.Predecessor != current.Revision {
		return fmt.Errorf("predecessor conflict for %s: current revision %q", next.Identity(), current.Revision)
	}
	if current.Revision == "" {
		if next.Retired || next.OriginalOwner != "" {
			return errors.New("cannot retire or transfer a missing registration")
		}
		return nil
	}
	if current.Registration.Owner != next.Registration.Owner {
		// The operator grants the incoming publisher authority for the exact
		// handoff document after checking both owners' approval or succession.
		expected := current.Registration
		expected.Owner = next.Registration.Owner
		expected.Runner = next.Registration.Runner
		if next.Retired != current.Retired || !reflect.DeepEqual(next.Registration, expected) {
			return errors.New("handoff may change only the owner and runner")
		}
		return verify("handoff/" + next.Revision)
	}
	if next.Retired && (current.Retired || !reflect.DeepEqual(next.Registration, current.Registration)) {
		return errors.New("retirement requires the current active registration")
	}
	return nil
}
