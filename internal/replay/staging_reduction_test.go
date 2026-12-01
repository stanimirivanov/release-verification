//go:build linux

package replay

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagingReductionPublicationRequiresFinalReport(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "stage")
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(filepath.Join(stage, "reduction.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "accepted-bundle.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	report := stagingReductionReport{Status: "verified", Stage: "complete"}
	if err := publishStagingReduction(stage, out, report, []byte("{}")); err == nil {
		t.Fatal("expected final report write to fail")
	}
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("output must remain absent when the report cannot be written: %v", err)
	}
}

func TestStagingReductionPublicationPreservesExistingOutput(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "stage")
	out := filepath.Join(dir, "out")
	for _, path := range []string{stage, out} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}

	report := stagingReductionReport{Status: "incomplete", Stage: "bundle identity"}
	if err := publishStagingReduction(stage, out, report, nil); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected publication to reject the existing directory: %v", err)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 0 {
		t.Fatalf("existing directory changed: %v (%v)", entries, err)
	}
}

func TestStagingResourceRecheckKeepsAmbiguousFailuresIncomplete(t *testing.T) {
	const baselineOutput = `{"observation":{"outcome":"passed","output":{"catalog":"accepted"}},"validationTimes":["2000-01-01T00:00:00Z","2000-01-01T00:00:01Z"]}`
	baseline := preparedStagingCase{
		spec: comparisonCases[0],
		stagingComparisonCase: stagingComparisonCase{
			Matching: comparisonCases[0].matches(),
			Traversal: stagingTraversal{
				Outcome: "passed", ObservationSHA: observationSHA(Observation{"passed", map[string]string{"catalog": "accepted"}}),
				ValidationTimes: []string{"2000-01-01T00:00:00Z", "2000-01-01T00:00:01Z"},
			},
		},
		exchanges: []stagingExchange{{body: `{"items":["retained","removed"]}`}, {body: `{"items":["second"]}`}, {body: `{"items":["third"]}`}},
	}
	trial := baseline
	trial.exchanges = []stagingExchange{{body: `{"items":["retained"]}`}, baseline.exchanges[1], baseline.exchanges[2]}
	const reject = "printf '%s\n' 'staging catalog observation is unverified' >&2; exit 1"
	for _, test := range []struct {
		name, baseline, trial, wantStage string
		canceled                         bool
	}{
		{"generic baseline failure", reject, reject, "closed-transport baseline", false},
		{"different trial diagnostic", "", "echo 'reader unavailable' >&2; exit 1", "closed-transport resource trial", false},
		{"trial emits output", "", "echo '{}'; " + reject, "closed-transport resource trial", false},
		{"different exit status", "", strings.Replace(reject, "exit 1", "exit 2", 1), "closed-transport resource trial", false},
		{"successful trial", "", fmt.Sprintf("echo '%s'", baselineOutput), "closed-transport resource trial", false},
		{"canceled parent", "", reject, "closed-transport baseline", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			baselineCommand := test.baseline
			if baselineCommand == "" {
				baselineCommand = fmt.Sprintf("echo '%s'; exit 0", baselineOutput)
			}
			runner := writeStagingTestRunner(t, fmt.Sprintf(`
[ "$#" -eq 3 ] && [ "$1" = --staging-verify ] && [ "$2" = --staging-pages ] && [ "$3" = 3 ] || exit 99
input=$(/bin/cat)
case "$input" in
    *'"removed"'*) %s ;;
    *) %s ;;
esac
`, baselineCommand, test.trial))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if test.canceled {
				cancel()
			}
			trialEvidence := stagingResourceTrial{Outcome: "incomplete", DeclaredResources: 4}
			err := recheckStagingResourceTrial(ctx, runner, baseline, trial, &trialEvidence)
			if err == nil || trialEvidence.Outcome != "incomplete" || trialEvidence.ServedResources != 0 ||
				trialEvidence.Stage != test.wantStage || (trialEvidence.ClosedTransport != nil && trialEvidence.ClosedTransport.TrialOutcome != "") {
				t.Fatalf("want incomplete trial at %s, got %+v (%v)", test.wantStage, trialEvidence, err)
			}
		})
	}
}
