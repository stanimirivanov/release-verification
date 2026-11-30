package assessment

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

type admission struct {
	Cursor     int
	Pins       string
	ID         string
	Generation int
}
type job struct {
	admission
	Case       *caseAttachment   `json:",omitempty"`
	Replay     *paginationReplay `json:",omitempty"`
	Input      live.Input
	Population registration.Population
	Scenarios  map[string]live.Scenario
	root       string
}

func (j job) dir() string { return filepath.Join(j.root, strconv.Itoa(j.Generation)) }
func hash(v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func read(path string, v any) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func (c coordinator) admit(r io.Reader, expectedPR, cursor int) (job, error) {
	var pins struct {
		live.Input
		Scenarios map[string]live.Scenario `json:"scenarios,omitempty"`
		Case      *caseAttachment          `json:"replayCase,omitempty"`
		Replay    *paginationReplay        `json:"paginationReplay,omitempty"`
	}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&pins); err != nil {
		return job{}, err
	}
	if err := d.Decode(new(any)); err != io.EOF || pins.Identity != "" {
		return job{}, errors.New("expected one whole-population PR request")
	}
	if expectedPR != 0 && pins.PR.Number != expectedPR {
		return job{}, errors.New("followed request changed PR number")
	}
	if err := pins.Validate(); err != nil {
		return job{}, err
	}
	root := filepath.Join(c.evidence, "assessments", hash([]any{c.provider, pins.PR.Number, c.target}))
	lock, err := filestate.Lock(root)
	if err != nil {
		return job{}, err
	}
	defer lock.Close()
	active := filepath.Join(root, "current.json")
	var previous admission
	if _, err := read(active, &previous); err != nil {
		return job{}, err
	}
	pinsID := hash(pins)
	if cursor == resumeCursor && previous.Generation != 0 && previous.Pins == pinsID {
		cursor = previous.Cursor
	}
	if cursor >= 0 && cursor < previous.Cursor {
		cursor = previous.Cursor
	}
	pop, err := registration.PinAt(c.store, c.provider, c.target, pins.PR, cursor)
	if err != nil {
		return job{}, err
	}
	j := job{Input: pins.Input, Replay: pins.Replay, Case: pins.Case, Population: pop, root: root, Scenarios: map[string]live.Scenario{}}
	for _, item := range pop.Obligations {
		if scenario, ok := pins.Scenarios[item.Identity()]; ok {
			j.Scenarios[item.Identity()] = scenario
			if err := j.request(item).Validate(); err != nil {
				return job{}, err
			}
		}
	}
	id := hash([]any{j.Input, j.Scenarios, pop.SnapshotRevision})
	if j.Replay != nil {
		id = hash([]any{id, j.Replay})
	}
	if j.Case != nil {
		id = hash([]any{id, j.Case})
	}
	j.admission = previous
	j.Cursor = pop.Cursor
	j.Pins = pinsID
	if j.ID != id {
		j.ID = id
		j.Generation++
		if err := filestate.Write(filepath.Join(j.dir(), "request.json"), j); err != nil {
			return job{}, err
		}
	}
	if j.admission != previous {
		if err := filestate.Write(active, j.admission); err != nil {
			return job{}, err
		}
	}
	return j, nil
}

func (j job) request(item registration.Obligation) live.Input {
	input := j.Input
	input.Identity = item.Identity()
	if v, ok := j.Scenarios[input.Identity]; ok {
		input.Scenario = &v
	}
	return input
}

// Carry the original request's population reference forward. Re-read its actual
// attempts and validate their pins and observed context before accepting them.
func sourcePath(dir string, input live.Input, r registration.Receipt) string {
	return filepath.Join(dir, "sources", hash([]any{input, r})+".json")
}
func (j job) remember(input live.Input, r registration.Receipt, report *live.Report) error {
	if input.Scenario == nil || report.Finding == "unresolved" {
		return nil
	}
	return filestate.Write(sourcePath(j.dir(), input, r), report.Request.Snapshot)
}
func (c coordinator) reuse(j job, input live.Input, r registration.Receipt) (*live.Report, error) {
	if j.Generation <= 1 || input.Scenario == nil {
		return nil, nil
	}
	var origin string
	path := sourcePath(filepath.Join(j.root, strconv.Itoa(j.Generation-1)), input, r)
	if ok, err := read(path, &origin); !ok || err != nil {
		return nil, err
	}
	report, err := live.Retained(input, r, origin, c.evidence)
	if err != nil {
		return nil, err
	}
	if report.Finding == "unresolved" {
		return nil, nil
	}
	return &report, nil
}
