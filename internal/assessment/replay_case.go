package assessment

import (
	"slices"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/internal/replay"
)

// A trusted provider publisher attaches a case at an exact registration
// revision. The consumer opts in to disclosure separately from the finding.
type caseAttachment struct {
	BaselineSHA          string           `json:"baselineSHA256"`
	CandidateSHA         string           `json:"candidateSHA256"`
	RegistrationRevision string           `json:"registrationRevision"`
	Reference            replay.Reference `json:"reference"`
}

func (c *caseAttachment) forFinding(item registration.Obligation, report *live.Report) *replay.Reference {
	if c == nil || report == nil || report.Finding != "newly exposed failure" ||
		c.RegistrationRevision != item.Revision || c.BaselineSHA != report.Request.BaselineSHA ||
		c.CandidateSHA != report.Request.CandidateSHA || c.BaselineSHA == "" || c.CandidateSHA == "" || c.Reference.RunnerSHA != item.Registration.AssertionRevision ||
		!slices.Contains(item.Registration.Disclosure.Fields, "replay") || !c.Reference.Valid() {
		return nil
	}
	var observed replay.Pair
	for _, a := range report.Attempts {
		if a.Outcome != "passed" && a.Outcome != "failed" {
			continue
		}
		o := replay.Observation{Outcome: a.Outcome, Output: a.Output}
		switch a.Side {
		case "baseline":
			observed.Baseline = o
		case "candidate":
			observed.Candidate = o
		}
	}
	if !observed.Complete() || observed.ObservationDigest() != c.Reference.ObservationSHA {
		return nil
	}
	r := c.Reference
	r.LiveFinding, r.Assessment = report.Finding, ""
	return &r
}
