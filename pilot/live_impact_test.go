package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type liveAttempt struct {
	Provider    string          `json:"provider"`
	ProviderSHA string          `json:"providerSHA256"`
	Endpoint    string          `json:"endpoint"`
	Output      *ConsumerOutput `json:"output"`
	Error       string          `json:"executionError,omitempty"`
}

type livePair struct {
	Consumer    string      `json:"consumer"`
	ConsumerSHA string      `json:"consumerSHA256"`
	Setup       string      `json:"setup"`
	Expected    []string    `json:"expectedItemIDs"`
	Baseline    liveAttempt `json:"baseline"`
	Candidate   liveAttempt `json:"candidate"`
	Finding     string      `json:"finding"`
}

func runConsumer(ctx context.Context, binary, endpoint string) (*ConsumerOutput, error) {
	data, err := exec.CommandContext(ctx, binary, "-endpoint", endpoint).Output()
	if err != nil {
		return nil, fmt.Errorf("consumer process: %w", err)
	}
	var output ConsumerOutput
	if err := json.Unmarshal(data, &output); err != nil {
		return nil, err
	}
	return &output, nil
}

func TestCrashedConsumer(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "crash")
	// A process can emit a plausible empty collection before it crashes.
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho '{\"itemIDs\":[],\"requestedCursors\":[\"\"]}'\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := runConsumer(t.Context(), binary, "")
	if err == nil || out != nil {
		t.Fatalf("crashed process yielded %v, %v", out, err)
	}
}

func TestComparisonRetainsEarlierLivePairsOnBuildFailure(t *testing.T) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	wrapper := `#!/bin/sh
for arg do
    if [ "$arg" = "-X main.variant=storefront-corrected" ]; then
        exit 97
    fi
done
exec "$RV_TEST_GO" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReduceCatalog$")
	cmd.Env = append(os.Environ(), "RV_EVIDENCE_DIR="+dir, "RV_TEST_GO="+goPath, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("comparison unexpectedly passed: %s", output)
	}
	data, err := os.ReadFile(filepath.Join(dir, "consumer-reduction.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report comparisonReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Status != "incomplete" || report.Stage != "live consumer build" ||
		!strings.Contains(report.Error, "exit status 97") || len(report.Live) != 2 ||
		report.Live[0].Finding != "newly exposed failure" || report.Live[1].Finding != "passed" {
		t.Fatalf("unexpected comparison evidence: %s", data)
	}
}

func TestLiveConsumerImpact(t *testing.T) {
	pairs, _, _, failure := runLiveMatrix(t)
	if dir := os.Getenv("RV_EVIDENCE_DIR"); dir != "" {
		writeReport(t, dir, "live-consumers.json", pairs)
	}
	if failure != nil {
		t.Fatalf("%s: %v", failure.stage, failure.err)
	}
}

type liveFailure struct {
	stage string
	err   error
}

func runLiveMatrix(t *testing.T) ([]livePair, map[string]string, [2]Capture, *liveFailure) {
	t.Helper()
	var captures [2]Capture
	binaries := map[string]string{}
	var pairs []livePair
	for _, tc := range []struct {
		revision                         string
		candidateItems, candidateCursors []string
		finding                          string
	}{
		{"storefront-original", []string{}, []string{""}, "newly exposed failure"},
		{"catalog-export", []string{"B"}, []string{"", "C"}, "passed"},
		{"storefront-corrected", []string{"B"}, []string{"", "C"}, "passed"},
	} {
		revision := tc.revision
		binary, err := buildVariant(t, t.Context(), "catalog-client", revision)
		if err != nil {
			return pairs, binaries, captures, &liveFailure{"live consumer build", err}
		}
		sha, err := fileDigest(binary)
		if err != nil {
			return pairs, binaries, captures, &liveFailure{"live consumer identity", fmt.Errorf("%s: %w", revision, err)}
		}
		binaries[revision] = binary
		pair := livePair{
			Consumer:    revision,
			ConsumerSHA: sha,
			Setup:       "fresh catalog process per attempt, seed A=other and B=selected, category=selected",
			Expected:    []string{"B"},
		}
		for i, variant := range []string{"baseline", "candidate"} {
			attempt := liveAttempt{Provider: variant}
			t.Run(revision+"/"+variant, func(t *testing.T) {
				endpoint, sha := startProvider(t, t.Context(), variant)
				attempt.ProviderSHA, attempt.Endpoint = sha, endpoint
				if revision == "storefront-original" {
					trace, err := Observe(t.Context(), endpoint)
					if err != nil {
						t.Fatal(err)
					}
					assertSequence(t, variant, trace)
					captures[i] = Capture{variant, sha, digest(contractBytes), trace}
				}
				out, err := runConsumer(t.Context(), binary, endpoint)
				if err != nil {
					attempt.Error = err.Error()
					t.Error(err)
					return
				}
				attempt.Output = out
				ids, cursors := []string{"B"}, []string{""}
				if variant == "candidate" {
					ids, cursors = tc.candidateItems, tc.candidateCursors
				}
				if out.ItemIDs == nil || !slices.Equal(out.ItemIDs, ids) || !slices.Equal(out.RequestedCursors, cursors) {
					t.Errorf("got %+v; want items %v and cursors %q", out, ids, cursors)
				}
			})
			if variant == "baseline" {
				pair.Baseline = attempt
			} else {
				pair.Candidate = attempt
			}
		}
		pair.Finding = ClassifyImpact(pair.Baseline.Output, pair.Candidate.Output)
		if pair.Finding != tc.finding {
			t.Errorf("%s: got %s, want %s", revision, pair.Finding, tc.finding)
		}
		pairs = append(pairs, pair)
	}
	return pairs, binaries, captures, nil
}

func writeReport(t *testing.T, dir, name string, report any) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeArtifact(filepath.Join(dir, name), append(data, '\n')); err != nil {
		t.Fatal(err)
	}
}
