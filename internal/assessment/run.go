// Package assessment publishes successive audience-filtered views of one pinned PR population.
package assessment

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/internal/replay"
)

type publication struct {
	Generation int               `json:"generation"`
	Assessment string            `json:"assessment"`
	Step       int               `json:"step"`
	Target     string            `json:"target"`
	Repository string            `json:"repository"`
	PR         int               `json:"pr"`
	Head       string            `json:"head"`
	Revision   string            `json:"revision"`
	Summary    string            `json:"summary"`
	Detail     string            `json:"detail"`
	Case       *replay.Reference `json:"replayCase,omitempty"`
	Replay     *replayReference  `json:"replay,omitempty"`
}

func Run(args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("assess", flag.ContinueOnError)
	provider := f.String("provider", "", "provider GitHub repository")
	target := f.String("target", "", "release target")
	store := f.String("store", "", "registry directory")
	routes := f.String("routes", "", "trusted runner routes")
	evidence := f.String("evidence", "", "private attempt directory")
	follow := f.String("follow", "", "watch an atomically replaced PR request file until removal")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *store == "" || *routes == "" || *evidence == "" {
		return errors.New("assess requires --provider, --target, --store, --routes and --evidence")
	}
	c := coordinator{*provider, *target, *store, *routes, *evidence}
	var mu sync.Mutex
	emit := func(p publication) error {
		mu.Lock()
		defer mu.Unlock()
		return json.NewEncoder(out).Encode(p)
	}
	if *follow != "" {
		return c.follow(*follow, emit)
	}
	j, err := c.admit(in, 0, -1)
	if err != nil {
		return err
	}
	return c.run(j, emit)
}

type coordinator struct{ provider, target, store, routes, evidence string }

const resumeCursor = -2

func (c coordinator) follow(path string, emit func(publication) error) (result error) {
	var workers sync.WaitGroup
	var last int
	var pr int
	var previousPins []byte
	var cursor int
	failures := make(chan error, 1)
	defer func() {
		workers.Wait()
		select {
		case err := <-failures:
			result = errors.Join(result, err)
		default:
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		pins, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && last != 0 {
			return nil
		}
		if err != nil {
			return err
		}
		limit := -1
		if previousPins == nil {
			limit = resumeCursor
		} else if bytes.Equal(pins, previousPins) {
			limit = cursor + 1
		}
		for {
			j, err := c.admit(bytes.NewReader(pins), pr, limit)
			if err != nil {
				return err
			}
			pr = j.Input.PR.Number
			if last != j.Generation {
				last = j.Generation
				workers.Add(1)
				go func() {
					defer workers.Done()
					if err := c.run(j, emit); err != nil {
						select {
						case failures <- err:
						default:
						}
					}
				}()
			}
			cursor = j.Population.Cursor
			if limit < 0 || cursor < limit {
				break
			}
			limit = cursor + 1
		}
		previousPins = pins
		select {
		case err := <-failures:
			return err
		case <-ticker.C:
		}
	}
}

func (c coordinator) run(j job, emit func(publication) error) error {
	dir := j.dir()
	lock, err := filestate.Lock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	var final publication
	if found, err := read(filepath.Join(dir, "final.json"), &final); err != nil {
		return err
	} else if found {
		return emit(final)
	}
	pop, input := j.Population, j.Input
	type completion struct {
		index  int
		report live.Report
	}
	done := make(chan completion, len(pop.Obligations))
	results := make([]*live.Report, len(pop.Obligations))
	// Queue the whole population before waiting. A slow runner cannot prevent
	// completed checks from reaching the publisher or exhaust local process slots.
	jobs := make(chan int, len(results))
	outstanding := 0
	for i, item := range pop.Obligations {
		request := j.request(item)
		reused, err := c.reuse(j, request, item.Receipt)
		if err != nil {
			return err
		}
		if reused != nil {
			results[i] = reused
			if err := j.remember(request, item.Receipt, reused); err != nil {
				return err
			}
			continue
		}
		jobs <- i
		outstanding++
	}
	close(jobs)
	for range min(8, outstanding) {
		go func() {
			for i := range jobs {
				item := pop.Obligations[i]
				request := j.request(item)
				report, err := live.Collect(request, item.Receipt, pop.SnapshotRevision, c.routes, c.evidence)
				if err != nil {
					report = live.Report{Finding: "unresolved", Reason: "no usable runner evidence"}
				}
				done <- completion{i, report}
			}
		}()
	}
	var previous string
	for completed := 0; ; completed++ {
		page := render(pop, input, results, j.ID, j.Replay, j.Case)
		page.Generation = j.Generation

		page.Target = c.target
		if completed == outstanding {
			if err := filestate.Write(filepath.Join(dir, "final.json"), page); err != nil {
				return err
			}
		}
		if page.Revision != previous {
			if err := emit(page); err != nil {
				return err
			}
			previous = page.Revision
		}
		if completed == outstanding {
			return nil
		}
		delivery := <-done
		item := pop.Obligations[delivery.index]
		if err := j.remember(j.request(item), item.Receipt, &delivery.report); err != nil {
			return err
		}
		results[delivery.index] = &delivery.report
	}
}

func render(pop registration.Population, input live.Input, results []*live.Report, assessment string, pagination *paginationReplay, replayCase *caseAttachment) publication {
	rows := visibleRows(pop, results, pagination, replayCase)
	// Bind the public revision to its precise scope, build pins and disclosed evidence.
	raw, _ := json.Marshal(struct {
		Population, Base, Baseline, Candidate, Assessment string
		Rows                                              []row
	}{pop.SnapshotRevision, input.Base, input.BaselineSHA, input.CandidateSHA, assessment, rows})
	revision := fmt.Sprintf("%x", sha256.Sum256(raw))
	p := publication{Assessment: assessment, Repository: pop.Provider, PR: pop.PR.Number, Head: pop.PR.Head, Revision: revision}
	for _, row := range rows {
		if row.Case != nil {
			ref := *row.Case
			ref.Assessment = revision
			p.Case = &ref
		}
		if row.Replay != nil {
			ref := *row.Replay
			ref.AssessmentRevision = revision
			p.Replay = &ref
		}
		if row.Status != "pending" {
			p.Step++
		}
	}
	p.Summary, p.Detail = surfaces(rows, p, pop, input)
	return p
}
