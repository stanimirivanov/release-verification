package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"reflect"
	"slices"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

const stagingReviewSchema = 1

type stagingReviewScope struct {
	Method            string `json:"method"`
	Route             string `json:"route"`
	Principal         string `json:"principal"`
	PrincipalAccess   string `json:"principalAccess"`
	StagingCapture    string `json:"stagingCapture"`
	ReplayEnvironment string `json:"replayEnvironment"`
}

var reviewScope = stagingReviewScope{
	Method: "GET", Route: stagingRoute, Principal: "argus-service", PrincipalAccess: "read-only",
	StagingCapture:    "Synthetic catalog in disposable Perfeng staging with a fresh snapshot per traversal.",
	ReplayEnvironment: "Isolated Microcks with both Perfeng builds stopped.",
}

var reviewRedactions = []string{
	"Credentials and cookies removed.",
	"Internal hosts and addresses replaced or removed.",
	"Trace and transport identifiers removed.",
	"Unapproved query parameters, headers and body fields removed.",
	"Live cursor and snapshot identifiers replaced with fixture aliases.",
}

type stagingReview struct {
	SchemaVersion       int                   `json:"schemaVersion"`
	Scope               stagingReviewScope    `json:"scope"`
	RedactionCategories []string              `json:"redactionCategories"`
	Proposed            stagingReviewRevision `json:"proposed"`
	Diff                stagingReviewDiff     `json:"diff"`
}

type stagingReviewRevision struct {
	BundleSHA256    string                       `json:"bundleSHA256"`
	MicrocksImage   string                       `json:"microcksImage"`
	ReductionSHA256 string                       `json:"reductionReportSHA256"`
	ReplaySHA256    string                       `json:"replayReportSHA256"`
	Cases           map[string]stagingReviewCase `json:"cases"`
	Reduction       stagingReductionReport       `json:"reduction"`
}

type stagingReviewCase struct {
	stagingTraversal
	ObservedPages int                 `json:"observedPages"`
	ClaimedPages  int                 `json:"claimedPages"`
	ObservedItems int                 `json:"observedItems"`
	ClaimedItems  int                 `json:"claimedItems"`
	CatalogSHA256 string              `json:"catalogSHA256"`
	Pages         []stagingReviewPage `json:"pages"`
	stagingReviewOffline
}

type stagingReviewPage struct {
	Index          int    `json:"index"`
	RequestCursor  string `json:"requestCursor"`
	ResponseCursor string `json:"responseCursor"`
	NextCursor     string `json:"nextCursor"`
	ResponseSHA    string `json:"responseSHA256"`
}

type stagingReviewOffline struct {
	Outcome         string             `json:"offlineOutcome"`
	Agreement       string             `json:"replayAgreement"`
	Protocol        stagingProtocol    `json:"replayProtocol"`
	CatalogReturned bool               `json:"catalogReturned"`
	UnknownCursor   int                `json:"unknownCursorHTTPStatus"`
	RetainedLink    *stagingReviewLink `json:"retainedLink,omitempty"`
}

type stagingReviewLink struct {
	Profile          string `json:"profile"`
	ApprovedBaseline string `json:"approvedBaseline"`
	ObservedOnPage   int    `json:"observedOnPage"`
}

type stagingReviewDiff struct {
	Kind               string                  `json:"kind"`
	BeforeBundleSHA256 string                  `json:"beforeBundleSHA256,omitempty"`
	AfterBundleSHA256  string                  `json:"afterBundleSHA256"`
	BeforeReviewSHA256 string                  `json:"beforeReviewSHA256,omitempty"`
	Cases              []stagingReviewCaseDiff `json:"cases"`
	BeforeReduction    *stagingReductionReport `json:"beforeReduction,omitempty"`
}

type stagingReviewCaseDiff struct {
	From          string            `json:"from"`
	To            string            `json:"to"`
	ChangedFields []string          `json:"changedFields"`
	Before        stagingReviewCase `json:"before"`
	After         stagingReviewCase `json:"after"`
}

func ReviewStaging(args []string) error {
	f := flag.NewFlagSet("review-staging", flag.ContinueOnError)
	bundle := f.String("bundle", "", "proposed staging comparison bundle")
	sha := f.String("sha256", "", "exact proposed bundle SHA-256")
	reduction := f.String("reduction", "", "verified staging reduction report")
	replay := f.String("replay", "", "verified offline replay report")
	out := f.String("out", "", "sanitized review document")
	acceptedBundle := f.String("accepted-bundle", "", "previously approved staging comparison bundle")
	acceptedReview := f.String("accepted-review", "", "previously signed staging review")
	acceptedPerfeng := f.String("accepted-perfeng-signature", "", "previous Perfeng scope and build confirmation")
	acceptedArgus := f.String("accepted-argus-signature", "", "previous Argus assertion owner approval")
	signers := f.String("signers", "", "independently trusted OpenSSH allowed-signers file")

	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *bundle == "" || !digest.MatchString(*sha) || *reduction == "" || *replay == "" || *out == "" {
		return errors.New("review-staging requires --bundle, --sha256, --reduction, --replay and --out")
	}
	previous := []string{*acceptedBundle, *acceptedReview, *acceptedPerfeng, *acceptedArgus, *signers}
	hasPrevious := slices.ContainsFunc(previous, func(path string) bool { return path != "" })
	inputs := []string{*bundle, *reduction, *replay}
	if hasPrevious {
		if slices.Contains(previous, "") {
			return errors.New("revision review requires --accepted-bundle, --accepted-review, --accepted-perfeng-signature, --accepted-argus-signature and --signers")
		}
		inputs = append(inputs, previous...)
	}
	if err := distinctOutput(*out, inputs...); err != nil {
		return err
	}
	prepared, err := loadStagingReviewBundle(*bundle, *sha)
	if err != nil {
		return err
	}
	proposed, err := reviewStagingRevision(prepared, *sha, *reduction, *replay)
	if err != nil {
		return err
	}
	review := stagingReview{
		SchemaVersion: stagingReviewSchema, Scope: reviewScope, RedactionCategories: reviewRedactions, Proposed: proposed,
		Diff: initialStagingReviewDiff(proposed),
	}
	if hasPrevious {
		files := stagingApprovalFiles{*acceptedReview, *acceptedPerfeng, *acceptedArgus, *signers}
		accepted, approval, err := loadAcceptedStagingReview(*acceptedBundle, files)
		if err != nil {
			return err
		}
		review.Diff = revisionStagingReviewDiff(accepted.Proposed, approval.ReviewSHA256, proposed)
	}
	return filestate.Write(*out, review)
}

func initialStagingReviewDiff(proposed stagingReviewRevision) stagingReviewDiff {
	return stagingReviewDiff{
		Kind: "baseline-to-candidate", AfterBundleSHA256: proposed.BundleSHA256,
		Cases: []stagingReviewCaseDiff{compareStagingReviewCases("baseline", "candidate", proposed.Cases["baseline"], proposed.Cases["candidate"])},
	}
}

func revisionStagingReviewDiff(accepted stagingReviewRevision, acceptedReviewSHA string, proposed stagingReviewRevision) stagingReviewDiff {
	diff := stagingReviewDiff{
		Kind: "accepted-to-proposed", BeforeBundleSHA256: accepted.BundleSHA256, AfterBundleSHA256: proposed.BundleSHA256,
		BeforeReviewSHA256: acceptedReviewSHA, Cases: []stagingReviewCaseDiff{},
	}
	for _, spec := range comparisonCases {
		before, after := accepted.Cases[spec.name], proposed.Cases[spec.name]
		if !reflect.DeepEqual(before, after) {
			diff.Cases = append(diff.Cases, compareStagingReviewCases(spec.name, spec.name, before, after))
		}
	}
	if !reflect.DeepEqual(accepted.Reduction, proposed.Reduction) {
		diff.BeforeReduction = &accepted.Reduction
	}
	return diff
}

func compareStagingReviewCases(from, to string, before, after stagingReviewCase) stagingReviewCaseDiff {
	// These allowlisted, decoded case summaries contain only JSON-safe values.
	fields := func(summary stagingReviewCase) map[string]json.RawMessage {
		wire, _ := json.Marshal(summary)
		var values map[string]json.RawMessage
		_ = json.Unmarshal(wire, &values)
		return values
	}
	lhs, rhs := fields(before), fields(after)
	var changed []string
	for field, previous := range lhs {
		if !bytes.Equal(previous, rhs[field]) {
			changed = append(changed, field)
		}
	}
	for field := range rhs {
		if _, present := lhs[field]; !present {
			changed = append(changed, field)
		}
	}
	slices.Sort(changed)
	return stagingReviewCaseDiff{From: from, To: to, ChangedFields: changed, Before: before, After: after}
}

func loadAcceptedStagingReview(bundle string, files stagingApprovalFiles) (stagingReview, stagingApprovalEvidence, error) {
	review, data, err := loadStagingReviewDocument(files.review)
	if err != nil {
		return review, stagingApprovalEvidence{}, err
	}
	approval, err := verifyStagingOwnerApprovals(context.Background(), data, files)
	if err != nil {
		return review, approval, err
	}
	sha := review.Proposed.BundleSHA256
	prepared, err := loadStagingReviewBundle(bundle, sha)
	if err != nil {
		return review, approval, err
	}
	return review, approval, validateStagingApprovalReview(review, sha, prepared)
}

func loadStagingReviewBundle(path, expectedSHA string) ([]preparedStagingCase, error) {
	data, err := readInput(path, 8<<20)
	if err != nil || SHA256(data) != expectedSHA {
		return nil, errors.New("staging replay bundle digest mismatch or bundle unreadable")
	}
	var bundle stagingComparisonBundle
	if decodeStaging(data, &bundle) != nil {
		return nil, errors.New("invalid staging comparison bundle JSON")
	}
	return prepareStagingComparison(bundle)
}

func reviewStagingRevision(prepared []preparedStagingCase, sha, reductionPath, replayPath string) (stagingReviewRevision, error) {
	revision := stagingReviewRevision{BundleSHA256: sha, MicrocksImage: microcksfixture.Image}
	reduction, err := readInput(reductionPath, 1<<20)
	if err != nil || decodeStaging(reduction, &revision.Reduction) != nil {
		return revision, errors.New("invalid staging reduction evidence")
	}
	expected, err := expectedStagingReduction(prepared, sha)
	if err != nil {
		return revision, err
	}
	if !reflect.DeepEqual(revision.Reduction, expected) {
		return revision, errors.New("staging reduction evidence does not verify the proposed bundle and trials")
	}
	revision.ReductionSHA256 = SHA256(reduction)
	replay, err := readInput(replayPath, 1<<20)
	var report stagingComparisonReport
	if err != nil || decodeStaging(replay, &report) != nil || report.Status != "verified" || report.Stage != "complete" ||
		report.BundleSHA != sha || report.LiveFinding != "newly exposed failure" || len(report.Cases) != len(prepared) {
		return revision, errors.New("invalid offline replay evidence for the proposed bundle")
	}
	revision.ReplaySHA256 = SHA256(replay)
	revision.Cases = make(map[string]stagingReviewCase, len(prepared))
	for _, c := range prepared {
		replayed := report.Cases[c.spec.name]
		if !verifiedStagingCaseEvidence(c, sha, replayed) {
			return revision, fmt.Errorf("%s: offline replay evidence does not match the capture", c.spec.name)
		}
		summary, err := summarizeStagingReviewCase(c)
		if err != nil {
			return revision, err
		}
		summary.stagingReviewOffline = reviewOffline(c.spec, replayed.UnmatchedStatuses["unknownCursor"])
		revision.Cases[c.spec.name] = summary
	}
	return revision, nil
}

func expectedStagingReduction(prepared []preparedStagingCase, sha string) (stagingReductionReport, error) {
	baseline := prepared[0]
	report := stagingReductionReport{
		Status: "verified", Stage: "complete", SourceSHA256: sha, AcceptedSHA256: sha,
		DuplicateBaseline: equivalentStagingDuplicate(baseline),
	}
	if err := recordStagingRetention(&report, prepared); err != nil {
		return report, err
	}
	trial, fixture, evidence, err := deriveStagingResourceTrial(baseline, sha, report.Retained["baseline"].Resources)
	if err != nil {
		return report, err
	}
	data, err := json.Marshal(fixture)
	if err != nil {
		return report, err
	}
	evidence.FixtureSHA256 = SHA256(append(data, '\n'))
	evidence.Outcome, evidence.Stage = "rejected", "complete"
	evidence.RunnerExitCode, evidence.RunnerMessage = 1, stagingReaderUnverifiedMessage
	evidence.ServedResources = evidence.DeclaredResources - 1
	evidence.Requests = stagingCaseRequests(trial)
	evidence.ClosedTransport = &stagingResourceRecheck{BaselineAgreement: "agreed", TrialOutcome: "rejected"}
	report.BaselineResourceTrial = evidence
	return report, nil
}

func stagingCaseRequests(c preparedStagingCase) []stagingRequestEvidence {
	requests := make([]stagingRequestEvidence, 0, len(c.exchanges))
	for i, exchange := range c.exchanges {
		requests = append(requests, stagingRequestEvidence{c.Matching[i], SHA256([]byte(exchange.body))})
	}
	return requests
}

func verifiedStagingCaseEvidence(c preparedStagingCase, sha string, replayed *stagingCaseReport) bool {
	if replayed == nil || !replayed.ReplayStartedAt.After(c.expiry) || replayed.Observation == nil ||
		observationSHA(*replayed.Observation) != c.Traversal.ObservationSHA ||
		c.Traversal.ObservationSHA != reviewObservationSHA(c.spec) {
		return false
	}
	if len(replayed.UnmatchedStatuses) != 5 {
		return false
	}
	for _, control := range []string{"unknownCursor", "emptyCursor", "extraQuery", "unmatchedMethod", "unmatchedPath"} {
		if status := replayed.UnmatchedStatuses[control]; status < 400 || status > 499 {
			return false
		}
	}
	expected := stagingCaseReport{
		stagingReport: newStagingReport(c.Traversal, microcksfixture.Image, sha, replayed.ReplayStartedAt),
		Requests:      stagingCaseRequests(c), RequestOrderBasis: "http",
	}
	expected.Status, expected.Stage, expected.Agreement, expected.ReplayProtocol = "verified", "complete", "agreed", stagingHTTP
	expected.ValidationTimes, expected.Observation, expected.UnmatchedStatuses =
		c.Traversal.ValidationTimes, replayed.Observation, replayed.UnmatchedStatuses
	return reflect.DeepEqual(replayed, &expected)
}

func summarizeStagingReviewCase(c preparedStagingCase) (stagingReviewCase, error) {
	summary := stagingReviewCase{stagingTraversal: c.Traversal, ObservedPages: len(c.exchanges)}
	for i, exchange := range c.exchanges {
		var page struct {
			Items []json.RawMessage
			Page  struct {
				Index      int
				Cursor     string
				NextCursor string
			}
			Snapshot struct {
				TotalPages int
				TotalItems int
				Reference  struct{ SHA256 string }
			}
		}
		if err := json.Unmarshal([]byte(exchange.body), &page); err != nil {
			return summary, errors.New("invalid reviewed catalog page")
		}
		summary.ClaimedPages, summary.ClaimedItems = page.Snapshot.TotalPages, page.Snapshot.TotalItems
		summary.CatalogSHA256 = page.Snapshot.Reference.SHA256
		summary.ObservedItems += len(page.Items)
		summary.Pages = append(summary.Pages, stagingReviewPage{
			Index: page.Page.Index, RequestCursor: c.Matching[i].cursor(),
			ResponseCursor: page.Page.Cursor, NextCursor: page.Page.NextCursor, ResponseSHA: SHA256([]byte(exchange.body)),
		})
	}
	return summary, nil
}

// The owner-defined pilot observation contains just the scoped outcome, observed
// page count and, on success, the two public synthetic links.
func reviewObservationSHA(spec stagingCaseSpec) string {
	output := map[string]any{
		"catalog": "rejected incomplete snapshot",
		"pages":   len(spec.reviewedPages),
	}
	if spec.outcome == "passed" {
		output["catalog"] = "accepted complete snapshot"
		output["profile"] = "checkout-smoke"
		output["approvedBaseline"] = "approved-baseline"
	}
	return observationSHA(Observation{Outcome: spec.outcome, Output: output})
}

func reviewOffline(spec stagingCaseSpec, unknownCursor int) stagingReviewOffline {
	out := stagingReviewOffline{Outcome: spec.outcome, Agreement: "agreed", Protocol: stagingHTTP, UnknownCursor: unknownCursor}
	if spec.outcome == "passed" {
		out.CatalogReturned = true
		out.RetainedLink = &stagingReviewLink{Profile: "checkout-smoke", ApprovedBaseline: "approved-baseline", ObservedOnPage: spec.claimedPages}
	}
	return out
}
