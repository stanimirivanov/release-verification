package assessment

import (
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/pilot"
)

func TestPaginationReplayDisclosure(t *testing.T) {
	pin := strings.Repeat("a", 64)
	reg := registration.Registration{Consumer: "m1/storefront-original", ConsumerRevision: pin,
		Disclosure: registration.Disclosure{Audience: []string{"github:example/api"}, Fields: []string{"outcome", "consumer", "replay"}}}
	pop := registration.Population{Snapshot: registration.Snapshot{Provider: "example/api", Obligations: []registration.Obligation{{Receipt: registration.Receipt{Registration: reg, Revision: pin}}}}}
	before := pilot.ConsumerOutput{ItemIDs: []string{"B"}, RequestedCursors: []string{""}}
	after := pilot.ConsumerOutput{ItemIDs: []string{}, RequestedCursors: []string{""}}
	input := live.Input{BaselineSHA: pin, CandidateSHA: pin}
	result := &live.Report{Finding: "newly exposed failure", Attempts: []live.Attempt{
		{Side: "baseline", ProviderSHA: pin, Outcome: "passed", Output: before, Config: paginationConfig, Start: paginationStart},
		{Side: "candidate", ProviderSHA: pin, Outcome: "failed", Output: after, Config: paginationConfig, Start: paginationStart},
	}}
	replay := paginationReplay{Reference: replayReference{Repository: "example/private", Run: "12", Artifact: "34",
		BundleSHA: pin, CaseSHA: pin, RunnerRevision: pin[:40]}, RegistrationRevision: pin, ConsumerSHA: pin,
		Baseline: paginationObservation{pin, before}, Candidate: paginationObservation{pin, after}}
	for _, name := range []string{"authorized", "restricted", "other live result", "invalid digest"} {
		t.Run(name, func(t *testing.T) {
			if name == "restricted" {
				pop.Obligations[0].Registration.Disclosure.Fields = []string{"outcome", "consumer"}
			} else {
				pop.Obligations[0].Registration.Disclosure.Fields = reg.Disclosure.Fields
			}
			ref := replay
			switch name {
			case "other live result":
				ref.Candidate.Output.RequestedCursors = []string{"unexpected"}
			case "invalid digest":
				ref.Reference.BundleSHA = "bad"
			}
			page := render(pop, input, []*live.Report{result}, "assessment", &ref, nil)
			if !strings.Contains(page.Detail, "newly exposed failure") || !strings.Contains(page.Summary, "1 newly broken") {
				t.Fatal("live finding disappeared")
			}
			allowed := name == "authorized"
			if (page.Replay != nil) != allowed || strings.Contains(page.Detail, "example/private/actions/runs/12/artifacts/34") != allowed {
				t.Fatalf("unexpected replay disclosure: %s", page.Detail)
			}
		})
	}
}
