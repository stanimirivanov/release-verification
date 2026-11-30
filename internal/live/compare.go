// Package live compares consumer-owned assertion observations for a provider PR.
package live

import (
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

type Report struct {
	Transport string    `json:"transportIssue,omitempty"`
	Request   Request   `json:"request"`
	Attempts  []Attempt `json:"attempts"`
	Finding   string    `json:"finding"`
	Reason    string    `json:"reason,omitempty"`
}

func compare(req Request, attempts []Attempt) Report {
	r := Report{Request: req, Attempts: []Attempt{}, Finding: "unresolved"}
	// Keep each distinct delivery as evidence, including both versions of a conflict.
	seen := make(map[[2]string][]Attempt)
	conflict := false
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
			continue
		}
		if prev, ok := completed[a.Side]; ok && (prev.Outcome != a.Outcome || !reflect.DeepEqual(prev.Output, a.Output) || !sameContext(prev, a)) {
			r.Reason = "completed retries disagree"
		}
		completed[a.Side] = a
	}
	if conflict {
		r.Reason = "conflicting observations for one attempt identity"
	}
	if r.Reason != "" {
		return r
	}
	before, b := completed["baseline"]
	after, c := completed["candidate"]
	switch {
	case !b || !c:
		r.Reason = "missing completed live attempt"
	case !sameContext(before, after):
		r.Reason = "configuration or starting conditions differ"
	case before.Outcome == "passed" && after.Outcome == "passed":
		r.Finding = "passed"
	case before.Outcome == "passed":
		r.Finding = "newly exposed failure"
	case after.Outcome == "passed":
		r.Finding = "recovered"
	default:
		r.Finding = "baseline failure"
	}
	return r
}

func sameContext(a, b Attempt) bool {
	return reflect.DeepEqual(a.Config, b.Config) && reflect.DeepEqual(a.Start, b.Start)
}
