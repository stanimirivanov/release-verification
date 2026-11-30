package assessment

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/pilot"
)

// paginationReplay is supplied by trusted CI from the verified M1 case and
// its artifact upload receipt. The observation pins stay private.
type paginationReplay struct {
	Reference            replayReference       `json:"reference"`
	RegistrationRevision string                `json:"registrationRevision"`
	ConsumerSHA          string                `json:"consumerSHA256"`
	Baseline             paginationObservation `json:"baseline"`
	Candidate            paginationObservation `json:"candidate"`
}

type paginationObservation struct {
	ProviderSHA string               `json:"providerSHA256"`
	Output      pilot.ConsumerOutput `json:"output"`
}

type replayReference struct {
	Repository         string `json:"repository"`
	Run                string `json:"producerRun"`
	Artifact           string `json:"artifactID"`
	BundleSHA          string `json:"bundleSHA256"`
	CaseSHA            string `json:"caseSHA256"`
	RunnerRevision     string `json:"runnerRevision"`
	AssessmentRevision string `json:"assessmentRevision,omitempty"`
	LiveFinding        string `json:"liveFinding,omitempty"`
}

var (
	replayRepo       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	githubID         = regexp.MustCompile(`^[1-9][0-9]*$`)
	digestPin        = regexp.MustCompile(`^[a-f0-9]{64}$`)
	commitPin        = regexp.MustCompile(`^[a-f0-9]{40}$`)
	paginationConfig = map[string]string{"category": "selected"}
	paginationStart  = map[string]string{"seed": "A=other,B=selected", "reset": "fresh catalog process"}
)

func (r replayReference) url() string {
	return fmt.Sprintf("https://github.com/%s/actions/runs/%s/artifacts/%s", r.Repository, r.Run, r.Artifact)
}

func (p *paginationReplay) forFinding(item registration.Obligation, report *live.Report) *replayReference {
	if p == nil || report == nil || report.Finding != "newly exposed failure" ||
		item.Revision != p.RegistrationRevision || item.Registration.Consumer != "m1/storefront-original" ||
		item.Registration.ConsumerRevision != p.ConsumerSHA ||
		!slices.Contains(item.Registration.Disclosure.Fields, "replay") {
		return nil
	}
	r := p.Reference
	if !replayRepo.MatchString(r.Repository) || !githubID.MatchString(r.Run) || !githubID.MatchString(r.Artifact) ||
		!digestPin.MatchString(r.BundleSHA) || !digestPin.MatchString(r.CaseSHA) || !commitPin.MatchString(r.RunnerRevision) ||
		pilot.ClassifyImpact(&p.Baseline.Output, &p.Candidate.Output) != report.Finding {
		return nil
	}
	for _, side := range []struct {
		name string
		want paginationObservation
	}{{"baseline", p.Baseline}, {"candidate", p.Candidate}} {
		if !slices.ContainsFunc(report.Attempts, func(a live.Attempt) bool {
			return matchesPagination(a, side.name, side.want)
		}) {
			return nil
		}
	}
	r.LiveFinding = report.Finding
	r.AssessmentRevision = ""
	return &r
}

func matchesPagination(a live.Attempt, side string, want paginationObservation) bool {
	if a.Side != side || a.ProviderSHA != want.ProviderSHA || a.Outcome != pilot.PaginationAssertion(&want.Output) ||
		!maps.Equal(a.Config, paginationConfig) || !maps.Equal(a.Start, paginationStart) {
		return false
	}
	data, err := json.Marshal(a.Output)
	var got pilot.ConsumerOutput
	return err == nil && json.Unmarshal(data, &got) == nil &&
		pilot.PaginationAssertion(&got) == a.Outcome &&
		slices.Equal(got.ItemIDs, want.Output.ItemIDs) && slices.Equal(got.RequestedCursors, want.Output.RequestedCursors)
}
