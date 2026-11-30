// Package assessment publishes successive audience-filtered views of one pinned PR population.
package assessment

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

type publication struct {
	Repository string `json:"repository"`
	PR         int    `json:"pr"`
	Head       string `json:"head"`
	Revision   string `json:"revision"`
	Summary    string `json:"summary"`
	Detail     string `json:"detail"`
}

func Run(args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("assess", flag.ContinueOnError)
	provider := f.String("provider", "", "provider GitHub repository")
	target := f.String("target", "", "release target")
	store := f.String("store", "", "registry directory")
	routes := f.String("routes", "", "trusted runner routes")
	evidence := f.String("evidence", "", "private attempt directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *store == "" || *routes == "" || *evidence == "" {
		return errors.New("assess requires --provider, --target, --store, --routes and --evidence")
	}
	var input live.Input
	d := json.NewDecoder(in)
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF || input.Identity != "" {
		return errors.New("expected one whole-population PR request")
	}
	if err := input.Validate(); err != nil {
		return err
	}
	pop, err := registration.Pin(*store, *provider, *target, input.PR)
	if err != nil {
		return err
	}
	type completion struct {
		index  int
		report live.Report
	}
	done := make(chan completion, len(pop.Obligations))
	results := make([]*live.Report, len(pop.Obligations))
	// Queue the whole population before waiting. A slow runner cannot prevent
	// completed checks from reaching the publisher or exhaust local process slots.
	jobs := make(chan int, len(results))
	for i := range results {
		jobs <- i
	}
	close(jobs)
	for range min(8, len(results)) {
		go func() {
			for i := range jobs {
				item := pop.Obligations[i]
				request := input
				request.Identity = item.Identity()
				report, err := live.Collect(request, item.Receipt, pop.SnapshotRevision, *routes, *evidence)
				if err != nil {
					report = live.Report{Finding: "unresolved", Reason: "no usable runner evidence"}
				}
				done <- completion{i, report}
			}
		}()
	}
	var previous string
	for completed := 0; ; completed++ {
		page := render(pop, input, results)
		if page.Revision != previous {
			if err := json.NewEncoder(out).Encode(page); err != nil {
				return err
			}
			previous = page.Revision
		}
		if completed == len(results) {
			return nil
		}
		delivery := <-done
		results[delivery.index] = &delivery.report
	}
}

func render(pop registration.Population, input live.Input, results []*live.Report) publication {
	rows := visibleRows(pop, results)
	// Bind the public revision to its precise scope, build pins and disclosed evidence.
	raw, _ := json.Marshal(struct {
		Population, Base, Baseline, Candidate string
		Rows                                  []row
	}{pop.SnapshotRevision, input.Base, input.BaselineSHA, input.CandidateSHA, rows})
	revision := fmt.Sprintf("%x", sha256.Sum256(raw))
	p := publication{Repository: pop.Provider, PR: pop.PR.Number, Head: pop.PR.Head, Revision: revision}
	p.Summary, p.Detail = surfaces(rows, p, pop, input)
	return p
}
