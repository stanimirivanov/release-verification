package replay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

const stagingMultiScenario = "perfeng-multi-page"

// These are the reviewed recorder projections of the pinned synthetic seed,
// with generatedAt and validUntil removed as for the single-page fixture.
// The truncated second page keeps the full catalog claim and ends the chain.
const (
	reviewedMultiFirstSHA     = "5f2a82a2481cfc2468d3c69af9854df991dd6e3456f0135f9f45444682c2ccd5"
	reviewedMultiSecondSHA    = "c45dedd8b60a688c21874f451c481ecc16f535e6c0b535c39ce2e3d23531823b"
	reviewedMultiFinalSHA     = "d8d83b4d8b9bde05ba79637920af065e09d4bbd91bfc87595673646034821568"
	reviewedTruncatedFinalSHA = "41cf1bf2ce400191530072e5d75f2de4b7c51b88216bfc7dd389cc4ec0e86a76"
)

type stagingCaseSpec struct {
	name, scenario, outcome string
	claimedPages            int
	reviewedPages           []string
}

var comparisonCases = []stagingCaseSpec{
	{"baseline", stagingMultiScenario, "passed", 3, []string{reviewedMultiFirstSHA, reviewedMultiSecondSHA, reviewedMultiFinalSHA}},
	{"candidate", stagingMultiScenario, "failed", 3, []string{reviewedMultiFirstSHA, reviewedTruncatedFinalSHA}},
	{"baseline-control", stagingScenario, "passed", 1, []string{reviewedSinglePageSHA}},
	{"candidate-control", stagingScenario, "passed", 1, []string{reviewedSinglePageSHA}},
}

func (spec stagingCaseSpec) matches() []requestMatch {
	matches := make([]requestMatch, len(spec.reviewedPages))
	for i := range matches {
		matches[i] = stagingMatch()
		if i > 0 {
			matches[i].RawQuery = fmt.Sprintf("cursor=page-%d", i)
		}
	}
	return matches
}

type stagingComparisonCase struct {
	HAR       string           `json:"sanitizedHAR"`
	Traversal stagingTraversal `json:"traversal"`
	Matching  []requestMatch   `json:"matching"`
}

type stagingComparisonBundle struct {
	SchemaVersion int                              `json:"schemaVersion"`
	Image         string                           `json:"microcksImage"`
	Cases         map[string]stagingComparisonCase `json:"cases"`
}

type stagingCaseReport struct {
	stagingReport
	Requests          []stagingRequestEvidence `json:"requests,omitempty"`
	RequestOrderBasis string                   `json:"requestOrderBasis,omitempty"`
}

type stagingComparisonReport struct {
	Status      string                        `json:"status"`
	Stage       string                        `json:"stage"`
	BundleSHA   string                        `json:"bundleSHA256"`
	LiveFinding string                        `json:"liveFinding,omitempty"`
	Approval    *stagingApprovalEvidence      `json:"approval,omitempty"`
	Cases       map[string]*stagingCaseReport `json:"cases,omitempty"`
}

func packageStagingComparison(capture, out string) error {
	bundle := stagingComparisonBundle{2, microcksfixture.Image, make(map[string]stagingComparisonCase)}
	for _, spec := range comparisonCases {
		source, har, err := loadStagingCapture(filepath.Join(capture, spec.name), out)
		if err != nil {
			return fmt.Errorf("%s: %w", spec.name, err)
		}
		bundle.Cases[spec.name] = stagingComparisonCase{har, source, spec.matches()}
	}
	if _, err := prepareStagingComparison(bundle); err != nil {
		return err
	}
	return filestate.Write(out, bundle)
}

type preparedStagingCase struct {
	stagingComparisonCase
	spec      stagingCaseSpec
	exchanges []stagingExchange
	expiry    time.Time
}

func prepareStagingComparison(bundle stagingComparisonBundle) ([]preparedStagingCase, error) {
	if bundle.SchemaVersion != 2 || bundle.Image != microcksfixture.Image || len(bundle.Cases) != len(comparisonCases) {
		return nil, errors.New("invalid staging comparison bundle")
	}
	baseline, candidate := bundle.Cases["baseline"].Traversal, bundle.Cases["candidate"].Traversal
	if baseline.ProviderSHA == candidate.ProviderSHA ||
		baseline.ProviderSHA != bundle.Cases["baseline-control"].Traversal.ProviderSHA ||
		candidate.ProviderSHA != bundle.Cases["candidate-control"].Traversal.ProviderSHA {
		return nil, errors.New("invalid staging comparison provider identities")
	}
	seen := make(map[string]bool)
	prepared := make([]preparedStagingCase, 0, len(comparisonCases))
	for _, spec := range comparisonCases {
		c := bundle.Cases[spec.name]
		source := c.Traversal
		if !validStagingTraversal(source, spec.scenario, spec.outcome) || source.ObservationSHA == "" ||
			source.ReaderRevision != baseline.ReaderRevision || seen[source.TraversalID] {
			return nil, fmt.Errorf("%s: invalid staging comparison traversal identity", spec.name)
		}
		want := spec.matches()
		if !slices.Equal(c.Matching, want) {
			return nil, fmt.Errorf("%s: invalid staging comparison matching rules", spec.name)
		}
		exchanges, expiry, err := validateStagingCapture(c.HAR, source, want, spec.reviewedPages)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", spec.name, err)
		}
		seen[source.TraversalID] = true
		prepared = append(prepared, preparedStagingCase{c, spec, exchanges, expiry})
	}
	return prepared, nil
}

type stagingSimulation func(context.Context, []microcksfixture.Artifact, func(*http.Client, string) error) error

func runStagingComparison(ctx context.Context, data []byte, runner, out string, started time.Time,
	report *stagingComparisonReport, simulate stagingSimulation,
) error {
	var bundle stagingComparisonBundle
	if decodeStaging(data, &bundle) != nil {
		return errors.New("invalid staging comparison bundle JSON")
	}
	prepared, err := prepareStagingComparison(bundle)
	if err != nil {
		return err
	}

	return runPreparedStagingComparison(ctx, runner, out, started, prepared, report, simulate)
}

func runPreparedStagingComparison(ctx context.Context, runner, out string, started time.Time,
	prepared []preparedStagingCase, report *stagingComparisonReport, simulate stagingSimulation,
) error {
	initStagingComparisonReport(report, started, prepared)
	if err := filestate.Write(out, report); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "rv-staging-replay-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	executable := filepath.Join(scratch, "runner")
	if err := pinExecutable(runner, executable, prepared[0].Traversal.ReaderRevision); err != nil {
		return err
	}

	report.Stage = "runner replay protocol"
	for _, caseReport := range report.Cases {
		caseReport.Stage = report.Stage
	}
	protocol, err := detectStagingProtocol(ctx, executable, true)
	if err != nil {
		return err
	}

	if report.Approval != nil && protocol != stagingHTTP {
		return errors.New("approved staging replay requires a pinned runner with multi-page HTTP replay")
	}

	return replayPreparedStagingComparison(ctx, executable, protocol, out, prepared, report, simulate)
}

func initStagingComparisonReport(report *stagingComparisonReport, started time.Time, prepared []preparedStagingCase) {
	// All sources now support the completed live comparison. Replay can only
	// update the verification of those results.
	report.LiveFinding = "newly exposed failure"
	report.Stage = "runner identity"
	report.Cases = make(map[string]*stagingCaseReport, len(prepared))
	for _, c := range prepared {
		caseReport := newStagingReport(c.Traversal, microcksfixture.Image, report.BundleSHA, started)
		caseReport.Stage = report.Stage
		report.Cases[c.spec.name] = &stagingCaseReport{stagingReport: caseReport}
	}
}

func replayPreparedStagingComparison(ctx context.Context, executable string, protocol stagingProtocol, out string,
	prepared []preparedStagingCase, report *stagingComparisonReport, simulate stagingSimulation,
) error {
	report.Stage = "case replay"
	var result error
	for _, c := range prepared {
		caseReport := report.Cases[c.spec.name]
		caseReport.ReplayProtocol = protocol
		if err := runStagingCase(ctx, c, executable, caseReport, simulate, report.Approval != nil); err != nil {
			result = errors.Join(result, fmt.Errorf("%s: %w", c.spec.name, err))
		}
		if err := filestate.Write(out, report); err != nil {
			return errors.Join(result, err)
		}
	}
	if result != nil {
		return result
	}
	report.Status, report.Stage = "verified", "complete"
	return nil
}

func runStagingCase(ctx context.Context, c preparedStagingCase, runner string,
	report *stagingCaseReport, simulate stagingSimulation, approved bool,
) error {
	return replayStagingCase(ctx, c, runner, report, simulate, func(observed stagingObservation, err error) error {
		if err != nil {
			return err
		}
		err = agreeStagingObservation(&report.stagingReport, observed)
		if approved && err != nil {
			report.Observation = nil
		}
		return err
	})
}

func replayStagingCase(ctx context.Context, c preparedStagingCase, runner string,
	report *stagingCaseReport, simulate stagingSimulation, observe func(stagingObservation, error) error,
) error {
	if err := ctx.Err(); err != nil {
		report.Stage = "case startup"
		return err
	}
	report.Stage = "snapshot expiry"
	if !report.ReplayStartedAt.After(c.expiry) {
		return errors.New("replay must start after the original snapshot expiry")
	}

	report.Stage = "Microcks startup and import"
	artifacts, err := stagingArtifacts(c.Matching, c.exchanges)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	err = simulate(ctx, artifacts, func(client *http.Client, host string) error {
		endpoint := host + stagingMockPath + c.Matching[0].Path
		report.Stage = "Microcks request matching"
		statuses, err := checkMicrocksMatching(ctx, client, endpoint)
		report.UnmatchedStatuses = statuses
		if err != nil {
			return err
		}

		report.Stage = "reader replay"
		observed, requests, err := replayStagingTraversal(ctx, report.ReplayProtocol, client, endpoint, runner,
			c.spec.claimedPages, c.Matching, c.exchanges, c.Traversal.ValidationTimes)
		if len(requests) > 0 {
			report.Requests = requests
			report.RequestOrderBasis = "http"
			if report.ReplayProtocol == stagingVerifiedBody {
				report.RequestOrderBasis = "closed-transport"
			}
		}
		return observe(observed, err)
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report.Status, report.Stage = "verified", "complete"
	return nil
}
