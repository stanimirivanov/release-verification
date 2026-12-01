package benchmark

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/registration"
)

var intakeConsumers = map[string]string{
	"stanimirivanov/perfeng-control-plane": "stanimirivanov/argus",
	"microcks/microcks":                    "stanimirivanov/release-verification",
}

type intakeInput struct {
	EvidenceKind     string         `json:"evidenceKind"`
	Streams          []intakeStream `json:"streams"`
	IndependentPairs []reviewedPair `json:"independentPairs,omitempty"`
}

type streamPin struct {
	Provider        string `json:"provider"`
	Consumer        string `json:"consumer"`
	Source          string `json:"source"`
	CIPolicy        string `json:"ciPolicy"`
	Workflow        string `json:"workflow"`
	WorkerClass     string `json:"workerClass"`
	FirstSequence   int    `json:"firstSequence"`
	ThroughSequence int    `json:"throughSequence"`
}

func (s streamPin) pair() string { return s.Provider + " → " + s.Consumer }

type intakeStream struct {
	streamPin
	Revisions []intakeRevision `json:"revisions"`
}

type revisionPin struct {
	Sequence         int                      `json:"sequence"`
	PR               registration.PullRequest `json:"pullRequest"`
	Base             string                   `json:"base"`
	ObservedAt       time.Time                `json:"observedAt"`
	Event            string                   `json:"event"`
	Mode             string                   `json:"mode"`
	Eligibility      string                   `json:"eligibility"`
	Reason           string                   `json:"reason,omitempty"`
	EnrollmentReview string                   `json:"enrollmentReview,omitempty"`
	BuildReceipt     string                   `json:"buildReceipt,omitempty"`
	Linked           []pullRequest            `json:"linkedPullRequests,omitempty"`
	Workflow         string                   `json:"workflow,omitempty"`
	WorkerClass      string                   `json:"workerClass,omitempty"`
}

type intakeRevision struct {
	revisionPin
	Enrollment *sourceEvidence `json:"enrollment,omitempty"`
	PaidExport *paidExport     `json:"paidExport,omitempty"`
}

type intakeResult struct {
	Version          int             `json:"version"`
	EvidenceKind     string          `json:"evidenceKind"`
	Streams          []streamPin     `json:"streams"`
	MissingStreams   []string        `json:"missingStreams"`
	IndependentPairs []reviewedPair  `json:"independentPairs"`
	Episodes         []intakeEpisode `json:"episodes"`
	Split            splitManifest   `json:"split"`
	Census           census          `json:"census"`
	FreezeEvidence   freezeEvidence  `json:"freezeEvidence"`
}

type freezeEvidence struct {
	EvidenceKind      string             `json:"evidenceKind"`
	Split             splitManifest      `json:"split"`
	Archives          []archive          `json:"archives"`
	CalibrationCosts  []observedCosts    `json:"calibrationCosts"`
	PolicyEnrollments []policyEnrollment `json:"policyEnrollments"`
}

type policyEnrollment struct {
	Episode          string     `json:"episode"`
	EnrollmentSHA256 string     `json:"enrollmentSHA256"`
	Enrollment       enrollment `json:"enrollment"`
}

type intakeEpisode struct {
	revisionPin
	Pair             string         `json:"pair"`
	ID               string         `json:"id,omitempty"`
	ArchiveSHA256    string         `json:"archiveSHA256,omitempty"`
	EnrollmentSHA256 string         `json:"enrollmentSHA256,omitempty"`
	Archive          *archive       `json:"archive,omitempty"`
	PaidExport       *paidExport    `json:"paidExport,omitempty"`
	PaidCosts        *observedCosts `json:"paidCosts,omitempty"`
	CostGaps         []string       `json:"costGaps"`
	Exclusions       []string       `json:"exclusions"`
}

func runIntake(in io.Reader, out io.Writer) error {
	var input intakeInput
	if err := decode(in, &input); err != nil {
		return err
	}
	result, err := collectIntake(input)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func collectIntake(input intakeInput) (intakeResult, error) {
	result := intakeResult{Version: 1, EvidenceKind: input.EvidenceKind, Streams: []streamPin{}, Episodes: []intakeEpisode{}}
	if input.EvidenceKind != "owner" && input.EvidenceKind != "synthetic" {
		return result, errors.New("expected owner or synthetic evidence kind")
	}
	if len(input.Streams) == 0 {
		return result, errors.New("expected at least one retained pair stream")
	}
	allowedPairs := make(map[string]bool, len(intakeConsumers))
	for provider, consumer := range intakeConsumers {
		allowedPairs[(streamPin{Provider: provider, Consumer: consumer}).pair()] = true
	}
	for _, review := range input.IndependentPairs {
		if !evidenceDigest(review.Source) {
			return result, fmt.Errorf("expected an immutable independence review reference for %q", review.Pair)
		}
	}
	var err error
	result.IndependentPairs, err = validateIndependentPairs(input.IndependentPairs, allowedPairs)
	if err != nil {
		return result, err
	}
	slices.SortFunc(input.Streams, func(a, b intakeStream) int { return cmp.Compare(a.Provider, b.Provider) })
	seenProviders := map[string]bool{}
	var archives []archive
	var pending []unarchivedRevision
	for _, stream := range input.Streams {
		if intakeConsumers[stream.Provider] != stream.Consumer || stream.Consumer == "" || seenProviders[stream.Provider] {
			return result, fmt.Errorf("unsupported or duplicate intake pair %q", stream.pair())
		}
		if err := stream.validate(); err != nil {
			return result, fmt.Errorf("intake pair %q: %w", stream.pair(), err)
		}
		seenProviders[stream.Provider] = true
		result.Streams = append(result.Streams, stream.streamPin)
		for _, revision := range stream.Revisions {
			row, err := reconcileIntakeEpisode(stream.streamPin, revision)
			if err != nil {
				return result, fmt.Errorf("intake pair %q sequence %d: %w", stream.pair(), revision.Sequence, err)
			}
			result.Episodes = append(result.Episodes, row)
			if row.Archive != nil {
				archives = append(archives, *row.Archive)
			} else if row.Eligibility == "eligible" {
				pending = append(pending, unarchivedRevision{PR: pullRequest{Provider: stream.Provider, Number: row.PR.Number}, Head: row.PR.Head,
					Base: row.Base, ObservedAt: row.ObservedAt, Linked: row.Linked})
			}
		}
	}
	result.MissingStreams = []string{}
	for provider, consumer := range intakeConsumers {
		if !seenProviders[provider] {
			result.MissingStreams = append(result.MissingStreams, (streamPin{Provider: provider, Consumer: consumer}).pair())
		}
	}
	slices.Sort(result.MissingStreams)
	result.Split, err = buildSplit(archives, pending)
	if err != nil {
		return result, err
	}
	result.Split.sealHoldout()
	result.Census, err = holdoutCensus(result.Split, archives, result.IndependentPairs)
	if err != nil {
		return result, err
	}
	result.FreezeEvidence = projectFreezeEvidence(input.EvidenceKind, result.Split, result.Episodes)
	return result, nil
}

func projectFreezeEvidence(evidenceKind string, split splitManifest, rows []intakeEpisode) freezeEvidence {
	result := freezeEvidence{EvidenceKind: evidenceKind, Split: split, Archives: []archive{},
		CalibrationCosts: []observedCosts{}, PolicyEnrollments: []policyEnrollment{}}
	byID := make(map[string]intakeEpisode, len(rows))
	for _, row := range rows {
		if row.Archive != nil {
			byID[row.ID] = row
		}
	}
	for _, group := range split.Groups {
		for _, entry := range group.Episodes {
			row := byID[entry.ID]
			switch group.Split {
			case "training", "calibration":
				result.Archives = append(result.Archives, *row.Archive)
			}
			if group.Split == "calibration" {
				result.CalibrationCosts = append(result.CalibrationCosts, *row.PaidCosts)
			}
			if group.Split == "calibration" || group.Split == "holdout" {
				enrolled := row.Archive.enrollment
				enrolled.CompletedAt = nil
				result.PolicyEnrollments = append(result.PolicyEnrollments, policyEnrollment{entry.ID, entry.EnrollmentSHA256, enrolled})
			}
		}
	}
	return result
}

func (s intakeStream) validate() error {
	if !evidenceDigest(s.Source) || !evidenceDigest(s.CIPolicy) ||
		strings.TrimSpace(s.Workflow) == "" || strings.TrimSpace(s.WorkerClass) == "" {
		return errors.New("expected immutable ledger and CI policy references and reviewed cost workflow and worker class")
	}
	if s.FirstSequence < 1 || s.ThroughSequence < s.FirstSequence-1 ||
		len(s.Revisions) != s.ThroughSequence-s.FirstSequence+1 || s.Revisions == nil {
		return errors.New("revision ledger must cover the entire consecutive sequence range")
	}
	slices.SortFunc(s.Revisions, func(a, b intakeRevision) int { return cmp.Compare(a.Sequence, b.Sequence) })
	var observed time.Time
	for i, revision := range s.Revisions {
		if revision.Sequence != s.FirstSequence+i {
			return errors.New("revision ledger has a skipped or duplicate sequence")
		}
		if revision.ObservedAt.IsZero() || revision.ObservedAt.Before(observed) {
			return errors.New("revision ledger must follow the original observation times")
		}
		observed = revision.ObservedAt
	}
	return nil
}

func evidenceDigest(ref string) bool {
	digest, ok := strings.CutPrefix(ref, "sha256:")
	return ok && sha256Text(digest)
}

func reconcileIntakeEpisode(stream streamPin, revision intakeRevision) (intakeEpisode, error) {
	row := intakeEpisode{revisionPin: revision.revisionPin, Pair: stream.pair(), CostGaps: []string{}, Exclusions: []string{}}
	if !evidenceDigest(revision.Event) || revision.PR.Number <= 0 ||
		!gitRevision(revision.PR.Head) || !gitRevision(revision.Base) {
		return row, errors.New("expected immutable provider event and PR coordinates")
	}
	if revision.Mode != "historical" && revision.Mode != "prospective" {
		return row, errors.New("intake mode must be historical or prospective")
	}
	if revision.Eligibility != "eligible" && revision.Eligibility != "excluded" {
		return row, errors.New("eligibility must be eligible or excluded under the retained CI policy")
	}
	if revision.Eligibility == "excluded" || revision.Enrollment == nil {
		if strings.TrimSpace(revision.Reason) == "" {
			return row, errors.New("expected a reason for exclusion or unavailable enrollment")
		}
		row.Exclusions = append(row.Exclusions, revision.Reason)
	}
	if revision.Enrollment == nil {
		if revision.PaidExport != nil {
			return row, errors.New("paid export requires the original frozen enrollment")
		}
		return row, nil
	}
	if len(revision.Linked) != 0 {
		return row, errors.New("record known links in lineage for an archived enrollment")
	}
	source := *revision.Enrollment
	if !evidenceDigest(revision.BuildReceipt) || !evidenceDigest(revision.EnrollmentReview) ||
		source.PR != revision.PR || source.Base != revision.Base || source.Snapshot.Provider != stream.Provider ||
		source.Lineage.EnrolledAt.Before(revision.ObservedAt) ||
		(source.Lineage.Cohort == "natural") != (revision.Eligibility == "eligible") {
		return row, errors.New("frozen enrollment must match the pinned provider event, build, review, chronology and cohort")
	}
	for _, item := range source.Snapshot.Obligations {
		if strings.ToLower(item.Registration.Consumer) != stream.Consumer {
			return row, errors.New("snapshot contains a consumer outside the reviewed pair")
		}
	}
	for _, obs := range source.Observations {
		if len(obs.RunnerCosts) != 0 {
			return row, errors.New("intake requires the original enrollment and separate exact paid export")
		}
	}
	archived, err := buildArchive(source)
	if err != nil {
		return row, err
	}
	if revision.PaidExport == nil {
		row.CostGaps = append(row.CostGaps, "paid owner export unavailable")
	} else {
		workflow, workerClass := cmp.Or(revision.Workflow, stream.Workflow), cmp.Or(revision.WorkerClass, stream.WorkerClass)
		paid, err := reconcilePaidExport(archived, workflow, workerClass, *revision.PaidExport)
		if err != nil {
			return row, err
		}
		archived, row.PaidCosts, row.PaidExport, row.CostGaps = paid.Archive, &paid.Costs, &paid.Export, paid.Gaps
		slices.Sort(row.CostGaps)
		if err := recordPaidOverhead(&archived, paid.Costs); err != nil {
			return row, err
		}
	}
	pinned, err := reviewArchive(archived)
	if err != nil {
		return row, err
	}
	row.ID, row.ArchiveSHA256, row.EnrollmentSHA256 = pinned.ID, pinned.ArchiveSHA256, pinned.EnrollmentSHA256
	row.Archive = &archived
	row.Exclusions = append(row.Exclusions, pinned.Exclusions...)
	return row, nil
}
