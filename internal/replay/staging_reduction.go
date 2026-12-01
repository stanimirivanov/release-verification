package replay

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

type stagingReductionReport struct {
	Status                string                      `json:"status"`
	Stage                 string                      `json:"stage"`
	SourceSHA256          string                      `json:"sourceBundleSHA256"`
	InputExchanges        int                         `json:"inputExchanges,omitempty"`
	RetainedExchanges     int                         `json:"retainedExchanges,omitempty"`
	Retained              map[string]stagingRetention `json:"retained,omitempty"`
	DuplicateBaseline     *stagingDuplicateTrial      `json:"duplicateBaseline,omitempty"`
	BaselineResourceTrial *stagingResourceTrial       `json:"baselineResourceTrial,omitempty"`
	AcceptedSHA256        string                      `json:"acceptedBundleSHA256,omitempty"`
}

type stagingRetention struct {
	Exchanges int    `json:"exchanges"`
	Resources int    `json:"resources"`
	Reason    string `json:"reason"`
}

type stagingDuplicateTrial struct {
	Outcome     string `json:"outcome"`
	TraversalID string `json:"traversalID,omitempty"`
	HARSHA256   string `json:"harSHA256,omitempty"`
	Exchanges   int    `json:"exchanges,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type stagingResourceTrial struct {
	Outcome               string                   `json:"outcome"`
	Stage                 string                   `json:"stage"`
	FixtureSHA256         string                   `json:"fixtureSHA256"`
	RemovedResourceID     string                   `json:"removedResourceID"`
	DeclaredResources     int                      `json:"declaredResources"`
	ServedResources       int                      `json:"servedResources"`
	DeclaredCatalogSHA256 string                   `json:"declaredCatalogSHA256"`
	RunnerExitCode        int                      `json:"runnerExitCode,omitempty"`
	RunnerMessage         string                   `json:"runnerMessage,omitempty"`
	Requests              []stagingRequestEvidence `json:"requests,omitempty"`
	Reason                string                   `json:"reason"`
}

type stagingPageItems struct {
	Items    []json.RawMessage `json:"items"`
	Snapshot struct {
		TotalItems int `json:"totalItems"`
		Reference  struct {
			SHA256 string `json:"sha256"`
		} `json:"reference"`
	} `json:"snapshot"`
}

// The trial fixture contains only the derived exchanges and the pins needed
// to interpret them. It has no valid replay bundle schema or live outcome.
type stagingTrialFixture struct {
	SourceBundleSHA256 string         `json:"sourceBundleSHA256"`
	BaseTraversalID    string         `json:"baseTraversalID"`
	Image              string         `json:"microcksImage"`
	ReaderRevision     string         `json:"readerRevision"`
	AssertionRevision  string         `json:"assertionRevision"`
	ValidationTimes    []string       `json:"validationTimes"`
	Matching           []requestMatch `json:"matching"`
	HAR                string         `json:"sanitizedHAR"`
}

func ReduceStaging(args []string) (result error) {
	f := flag.NewFlagSet("reduce-staging", flag.ContinueOnError)
	source := f.String("bundle", "", "source staging comparison bundle")
	sourceSHA := f.String("sha256", "", "expected source bundle SHA-256")
	duplicate := f.String("duplicate-baseline", "", "sanitized capture directory for the duplicate baseline")
	runner := f.String("runner", "", "locally authorized Argus executable pinned in the comparison")
	out := f.String("out", "", "new reduction evidence directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *source == "" || !digest.MatchString(*sourceSHA) || *duplicate == "" || *runner == "" || *out == "" {
		return errors.New("reduce-staging requires --bundle, --sha256, --duplicate-baseline, --runner and --out")
	}
	if err := os.Mkdir(*out, 0700); err != nil {
		return err
	}
	report := stagingReductionReport{Status: "incomplete", Stage: "bundle identity", SourceSHA256: *sourceSHA}
	reportPath := filepath.Join(*out, "reduction.json")
	if err := filestate.Write(reportPath, report); err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, filestate.Write(reportPath, report))
	}()

	data, err := readInput(*source, 8<<20)
	if err != nil || SHA256(data) != *sourceSHA {
		return errors.New("staging replay bundle digest mismatch or bundle unreadable")
	}
	report.Stage = "bundle validation"
	var bundle stagingComparisonBundle
	if decodeStaging(data, &bundle) != nil {
		return errors.New("invalid staging comparison bundle JSON")
	}
	prepared, err := prepareStagingComparison(bundle)
	if err != nil {
		return err
	}
	baseline := prepared[0]
	report.Stage = "duplicate equivalence"
	report.DuplicateBaseline = &stagingDuplicateTrial{Outcome: "incomplete"}
	traversal, har, err := loadStagingCapture(*duplicate, reportPath)
	if err != nil {
		return err
	}
	if har != baseline.HAR || !reflect.DeepEqual(traversal, baseline.Traversal) {
		report.DuplicateBaseline.Outcome = "ineligible"
		return errors.New("duplicate capture must exactly match the retained baseline traversal")
	}

	report.DuplicateBaseline.TraversalID = traversal.TraversalID
	report.DuplicateBaseline.HARSHA256 = traversal.HARSHA256
	report.DuplicateBaseline.Exchanges = len(baseline.exchanges)
	report.DuplicateBaseline.Reason = "The extra capture repeats the same traversal, ordered exchanges, clocks and live observation."
	if err := recordStagingRetention(&report, prepared); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	started := time.Now().UTC()
	scratch, err := os.MkdirTemp(*out, ".reduction-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	executable := filepath.Join(scratch, "runner")
	report.Stage = "runner identity"
	if err := pinExecutable(*runner, executable, baseline.Traversal.ReaderRevision); err != nil {
		return err
	}
	report.Stage = "runner replay protocol"
	protocol, err := detectStagingProtocol(ctx, executable, true)
	if err != nil {
		return err
	}
	if protocol != stagingHTTP {
		return errors.New("staging reduction requires a pinned runner with multi-page HTTP replay")
	}

	report.Stage = "retained comparison replay"
	replayPath := filepath.Join(*out, "accepted-replay.json")
	comparison := stagingComparisonReport{Status: "incomplete", BundleSHA: *sourceSHA}
	initStagingComparisonReport(&comparison, started, prepared)
	err = replayPreparedStagingComparison(ctx, executable, protocol, replayPath, prepared, &comparison, microcksfixture.RunIsolated)
	if err := errors.Join(err, filestate.Write(replayPath, comparison)); err != nil {
		return err
	}
	report.DuplicateBaseline.Outcome = "removed"

	report.Stage = "baseline resource trial"
	if err := runStagingResourceTrial(ctx, &report, baseline, executable, *out, started); err != nil {
		return err
	}

	report.Stage = "accepted bundle publication"
	staged := filepath.Join(scratch, "accepted-bundle.json")
	if err := os.WriteFile(staged, data, 0600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(staged, filepath.Join(*out, "accepted-bundle.json")); err != nil {
		return err
	}
	report.AcceptedSHA256 = *sourceSHA
	report.Status, report.Stage = "verified", "complete"
	return nil
}

func recordStagingRetention(report *stagingReductionReport, prepared []preparedStagingCase) error {
	reasons := map[string]string{
		"baseline":          "All three pages and every integrity-covered resource are needed for baseline acceptance.",
		"candidate":         "Both observed pages preserve the early termination and rejection without a catalog.",
		"baseline-control":  "The complete one-page catalog verifies baseline single-page success.",
		"candidate-control": "The complete one-page catalog verifies candidate single-page success.",
	}
	report.Retained = make(map[string]stagingRetention, len(prepared))
	for _, c := range prepared {
		retained := stagingRetention{Exchanges: len(c.exchanges), Reason: reasons[c.spec.name]}
		for _, exchange := range c.exchanges {
			var page stagingPageItems
			if err := json.Unmarshal([]byte(exchange.body), &page); err != nil {
				return err
			}
			retained.Resources += len(page.Items)
		}
		report.Retained[c.spec.name] = retained
		report.RetainedExchanges += retained.Exchanges
	}
	report.InputExchanges = report.RetainedExchanges + report.DuplicateBaseline.Exchanges
	return nil
}

func runStagingResourceTrial(ctx context.Context, report *stagingReductionReport, baseline preparedStagingCase,
	runner, out string, started time.Time,
) error {
	// Omit the final item on the first page. Keep the pagination envelope,
	// snapshot claim, and both continuation responses unchanged.
	trial := baseline
	trial.exchanges = slices.Clone(baseline.exchanges)
	original := []byte(trial.exchanges[0].body)
	var page stagingPageItems
	if err := json.Unmarshal(original, &page); err != nil {
		return err
	}
	if len(page.Items) < 2 || page.Snapshot.TotalItems != report.Retained["baseline"].Resources ||
		!digest.MatchString(page.Snapshot.Reference.SHA256) {
		return errors.New("invalid baseline resource trial claims")
	}
	var removed struct {
		Reference struct{ ID string } `json:"reference"`
	}
	if err := json.Unmarshal(page.Items[len(page.Items)-1], &removed); err != nil || removed.Reference.ID == "" {
		return errors.New("invalid baseline resource trial item")
	}

	var body map[string]json.RawMessage
	if err := json.Unmarshal(original, &body); err != nil {
		return err
	}
	items, err := json.Marshal(page.Items[:len(page.Items)-1])
	if err != nil {
		return err
	}
	body["items"] = items
	changed, err := json.Marshal(body)
	if err != nil {
		return err
	}
	trial.exchanges[0].body = string(changed)
	har, err := json.Marshal(recorderHAR(trial.exchanges, trial.Matching))
	if err != nil {
		return err
	}
	fixture := stagingTrialFixture{
		SourceBundleSHA256: report.SourceSHA256, BaseTraversalID: trial.Traversal.TraversalID, Image: microcksfixture.Image,
		ReaderRevision: trial.Traversal.ReaderRevision, AssertionRevision: trial.Traversal.Assertion,
		ValidationTimes: trial.Traversal.ValidationTimes, Matching: trial.Matching, HAR: string(har),
	}
	path := filepath.Join(out, "baseline-resource-trial.json")
	if err := filestate.Write(path, fixture); err != nil {
		return err
	}
	wire, err := readInput(path, 8<<20)
	if err != nil {
		return err
	}
	evidence := &stagingResourceTrial{
		Outcome: "incomplete", FixtureSHA256: SHA256(wire), RemovedResourceID: removed.Reference.ID,
		DeclaredResources: page.Snapshot.TotalItems, ServedResources: page.Snapshot.TotalItems - 1,
		DeclaredCatalogSHA256: page.Snapshot.Reference.SHA256,
		Reason:                "Removing the resource leaves the original count and catalog digest claiming the complete snapshot.",
	}
	report.BaselineResourceTrial = evidence
	caseReport := stagingCaseReport{stagingReport: newStagingReport(trial.Traversal, microcksfixture.Image, evidence.FixtureSHA256, started)}
	caseReport.ReplayProtocol = stagingHTTP
	err = replayStagingCase(ctx, trial, runner, &caseReport, microcksfixture.RunIsolated, func(_ stagingObservation, err error) error {
		if errors.Is(err, errStagingReaderUnverified) && len(caseReport.Requests) == len(trial.exchanges) {
			caseReport.Stage = "Microcks cleanup"
			return nil
		}
		if err != nil {
			return err
		}
		return errors.New("reader returned an observation for the resource removal trial")
	})
	evidence.Stage, evidence.Requests = caseReport.Stage, caseReport.Requests
	if err != nil {
		return fmt.Errorf("baseline resource trial: %w", err)
	}
	evidence.Outcome, evidence.RunnerExitCode, evidence.RunnerMessage = "rejected", 1, stagingReaderUnverifiedMessage
	return nil
}
