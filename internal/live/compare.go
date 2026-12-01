// Package live compares consumer-owned assertion observations for a provider PR.
package live

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/stanimirivanov/release-verification/internal/registration"
)

// Input is provided by trusted provider CI using its PR event and build receipts.
type Scenario struct {
	Config map[string]string `json:"configuration"`
	Start  map[string]string `json:"startingConditions"`
}

type Input struct {
	Scenario     *Scenario                `json:"scenario,omitempty"`
	PR           registration.PullRequest `json:"pullRequest"`
	Base         string                   `json:"base"`
	BaselineSHA  string                   `json:"baselineSHA256"`
	CandidateSHA string                   `json:"candidateSHA256"`
	Identity     string                   `json:"registrationIdentity"`
}

type Request struct {
	Input
	RequestID string               `json:"requestID"`
	Snapshot  string               `json:"snapshotRevision"`
	Receipt   registration.Receipt `json:"receipt"`
}

// Attempt is emitted by the registered runner. Pins describe what it exercised.
type Attempt struct {
	RequestID   string            `json:"requestID"`
	Producer    string            `json:"producer"`
	ID          string            `json:"attemptID"`
	Side        string            `json:"side"`
	Mode        string            `json:"mode"`
	ProviderSHA string            `json:"providerSHA256"`
	Consumer    string            `json:"consumerRevision"`
	Assertion   string            `json:"assertionRevision"`
	Config      map[string]string `json:"configuration"`
	Start       map[string]string `json:"startingConditions"`
	Outcome     string            `json:"outcome"`
	Output      any               `json:"output"`
}

// NewlyExposedFailure is the paired finding when only the candidate fails.
const NewlyExposedFailure = "newly exposed failure"

type Report struct {
	Transport string    `json:"transportIssue,omitempty"`
	Request   Request   `json:"request"`
	Attempts  []Attempt `json:"attempts"`
	Finding   string    `json:"finding"`
	Reason    string    `json:"reason,omitempty"`
}

func compare(req Request, attempts []Attempt) Report {
	report, _ := examine(req, attempts)
	return report
}

func examine(req Request, attempts []Attempt) (Report, string) {
	r := Report{Request: req, Attempts: []Attempt{}, Finding: "unresolved"}
	// Keep each distinct delivery as evidence, including both versions of a conflict.
	seen := make(map[[2]string][]Attempt)
	conflict := false
	var contradiction string
	completed := make(map[string]Attempt)
	for _, a := range attempts {
		key := [2]string{a.Producer, a.ID}
		previous := seen[key]
		if slices.ContainsFunc(previous, func(other Attempt) bool { return reflect.DeepEqual(other, a) }) {
			continue
		}
		if len(previous) > 0 {
			conflict = true
		}
		seen[key] = append(previous, a)
		r.Attempts = append(r.Attempts, a)
		reg := req.Receipt.Registration
		wantSHA := req.BaselineSHA
		if a.Side == "candidate" {
			wantSHA = req.CandidateSHA
		}
		if (a.Side != "baseline" && a.Side != "candidate") || a.RequestID != req.RequestID || a.Producer != reg.Runner || strings.TrimSpace(a.ID) == "" || a.Mode != "live" || a.ProviderSHA != wantSHA || a.Consumer != reg.ConsumerRevision || a.Assertion != reg.AssertionRevision {
			r.Reason = "attempt identity, mode or artifact pins do not match the request"
			continue
		}
		if a.Outcome == "interrupted" && a.Output == nil {
			continue
		}
		if (a.Outcome != "passed" && a.Outcome != "failed") || a.Output == nil || a.Config == nil || len(a.Start) == 0 {
			r.Reason = "incomplete assertion observation"
			continue
		}
		if req.Scenario != nil && (!reflect.DeepEqual(a.Config, req.Scenario.Config) || !reflect.DeepEqual(a.Start, req.Scenario.Start)) {
			r.Reason = "observations do not match requested scenario"
			contradiction = r.Reason
			continue
		}
		if prev, ok := completed[a.Side]; ok && (prev.Outcome != a.Outcome || !reflect.DeepEqual(prev.Output, a.Output) || !sameContext(prev, a)) {
			r.Reason = "completed retries disagree"
			contradiction = r.Reason
		}
		completed[a.Side] = a
	}
	if conflict {
		r.Reason = "conflicting observations for one attempt identity"
		contradiction = r.Reason
	}
	if r.Reason != "" {
		return r, contradiction
	}
	before, b := completed["baseline"]
	after, c := completed["candidate"]
	switch {
	case !b || !c:
		r.Reason = "missing completed live attempt"
	case !sameContext(before, after):
		r.Reason = "configuration or starting conditions differ"
		contradiction = r.Reason
	case before.Outcome == "passed" && after.Outcome == "passed":
		r.Finding = "passed"
	case before.Outcome == "passed":
		r.Finding = NewlyExposedFailure
	case after.Outcome == "passed":
		r.Finding = "recovered"
	default:
		r.Finding = "baseline failure"
	}
	return r, contradiction
}

func sameContext(a, b Attempt) bool {
	return reflect.DeepEqual(a.Config, b.Config) && reflect.DeepEqual(a.Start, b.Start)
}

// ReviewResult retains the checked M2 report and information the benchmark
// uses to distinguish contradictory evidence and reproducible failures.
type ReviewResult struct {
	Report            Report
	Contradiction     string
	CandidateFailures int
}

// Review validates a retained report against independent episode inputs and
// re-evaluates its observations with the M2 paired comparison rules.
func Review(report Report, input Input, receipt registration.Receipt, snapshot string, scenario Scenario) (ReviewResult, error) {
	input.Scenario = report.Request.Scenario
	if !reflect.DeepEqual(makeRequest(input, receipt, snapshot), report.Request) {
		return ReviewResult{}, errors.New("M2 report request does not match the pinned episode and registration")
	}
	if input.Scenario != nil && !reflect.DeepEqual(*input.Scenario, scenario) {
		return ReviewResult{}, errors.New("M2 report requested a different scenario")
	}
	// Historical reports may omit the requested scenario. Check their actual
	// settings against the pinned archive scenario without changing the ID.
	req := report.Request
	req.Scenario = &scenario
	rechecked, contradiction := examine(req, report.Attempts)
	rechecked.Request = report.Request
	rechecked.Transport = report.Transport
	result := ReviewResult{Report: rechecked, Contradiction: contradiction}
	if rechecked.Finding == NewlyExposedFailure {
		for _, attempt := range rechecked.Attempts {
			if attempt.Side == "candidate" && attempt.Outcome == "failed" {
				result.CandidateFailures++
			}
		}
	}
	return result, nil
}
