package assessment

import (
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/internal/replay"
)

func TestPublishedCaseBindsCompletedLivePair(t *testing.T) {
	pin := strings.Repeat("a", 64)
	pair := replay.Pair{
		Baseline:  replay.Observation{Outcome: "passed", Output: map[string]any{"ready": true}},
		Candidate: replay.Observation{Outcome: "failed", Output: map[string]any{"ready": false}},
	}
	reg := registration.Registration{Consumer: "example/consumer", AssertionRevision: pin,
		Disclosure: registration.Disclosure{Audience: []string{"github:example/provider"}, Fields: []string{"outcome", "replay"}}}
	population := registration.Population{Snapshot: registration.Snapshot{Provider: "example/provider",
		Obligations: []registration.Obligation{{Receipt: registration.Receipt{Revision: pin, Registration: reg}}}}}
	input := live.Input{BaselineSHA: pin, CandidateSHA: pin}
	report := &live.Report{Finding: "newly exposed failure", Request: live.Request{Input: input}, Attempts: []live.Attempt{
		{Side: "baseline", Outcome: pair.Baseline.Outcome, Output: pair.Baseline.Output},
		{Side: "candidate", Outcome: pair.Candidate.Outcome, Output: pair.Candidate.Output},
	}}
	attachment := caseAttachment{RegistrationRevision: pin, BaselineSHA: pin, CandidateSHA: pin,
		Reference: replay.Reference{Repository: "example/private", Commit: pin[:40], BundleSHA: pin, RunnerSHA: pin,
			ObservationSHA: pair.ObservationDigest()}}
	for _, name := range []string{"authorized", "restricted", "other build", "different observations"} {
		t.Run(name, func(t *testing.T) {
			caseFor := attachment
			registration := &population.Obligations[0].Registration
			registration.Disclosure.Fields = reg.Disclosure.Fields
			switch name {
			case "restricted":
				registration.Disclosure.Fields = []string{"outcome"}
			case "other build":
				caseFor.CandidateSHA = strings.Repeat("f", 64)
			case "different observations":
				caseFor.Reference.ObservationSHA = pin
			}
			page := render(population, input, []*live.Report{report}, "assessment", nil, &caseFor)
			allowed := name == "authorized"
			if !strings.Contains(page.Summary, "1 newly broken") || (page.Case != nil) != allowed ||
				strings.Contains(page.Detail, "example/private") != allowed {
				t.Fatalf("unexpected case disclosure on live finding: %s", page.Detail)
			}
		})
	}
}
