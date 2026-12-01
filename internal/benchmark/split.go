package benchmark

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/live"
)

type census struct {
	CompleteHoldoutGroups  int      `json:"completeHoldoutGroups"`
	ConfirmedHoldoutGroups int      `json:"confirmedHoldoutGroups"`
	HoldoutPairs           []string `json:"holdoutPairs"`
	CompleteGroupGap       int      `json:"completeGroupGap"`
	ConfirmedGroupGap      int      `json:"confirmedGroupGap"`
	PairGap                int      `json:"pairGap"`
}

type splitManifest struct {
	Version int     `json:"version"`
	Groups  []group `json:"groups"`
}

type group struct {
	ID         string    `json:"id"`
	Split      string    `json:"split"`
	LastIntake time.Time `json:"lastIntake"`
	Episodes   []episode `json:"episodes"`
}

type episode struct {
	ID               string     `json:"id"`
	ArchiveSHA256    string     `json:"archiveSHA256"`
	EnrollmentSHA256 string     `json:"enrollmentSHA256,omitempty"`
	Cohort           string     `json:"cohort"`
	FeatureCutoff    time.Time  `json:"featureCutoff"`
	CompletedAt      *time.Time `json:"completedAt,omitempty"`
	Pairs            []string   `json:"pairs"`
	Exclusions       []string   `json:"exclusions"`
	History          []string   `json:"history"`
}

var repoName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*/[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func (p pullRequest) key() string {
	return fmt.Sprintf("%s#%d", strings.ToLower(p.Provider), p.Number)
}

type links map[string]string

func (l links) group(id string) string {
	for l[id] != "" {
		id = l[id]
	}
	return id
}

func (l links) join(a, b string) {
	a, b = l.group(a), l.group(b)
	if a != b {
		l[max(a, b)] = min(a, b)
	}
}

func buildSplit(archives []archive) (splitManifest, error) {
	lineage := make(links)
	groups := make(map[string]*group)
	seen := make(map[string]bool)
	for _, a := range archives {
		pr := pullRequest{a.Snapshot.Provider, a.PR.Number}.key()
		for _, linked := range a.Lineage.Linked {
			if linked.Number <= 0 || !repoName.MatchString(linked.Provider) {
				return splitManifest{}, fmt.Errorf("invalid linked pull request for %s", pr)
			}
			lineage.join(pr, linked.key())
		}
	}

	for _, a := range archives {
		e, err := reviewArchive(a)
		if err != nil {
			return splitManifest{}, err
		}
		if seen[e.ID] {
			return splitManifest{}, fmt.Errorf("duplicate archived episode %s", e.ID)
		}
		seen[e.ID] = true
		id := lineage.group(pullRequest{a.Snapshot.Provider, a.PR.Number}.key())
		if groups[id] == nil {
			groups[id] = &group{ID: id}
		}
		g := groups[id]
		g.Episodes = append(g.Episodes, e)
		if e.FeatureCutoff.After(g.LastIntake) {
			g.LastIntake = e.FeatureCutoff
		}
	}

	result := splitManifest{Version: 1, Groups: []group{}}
	result.Groups = make([]group, 0, len(groups))
	var completeNatural int
	for _, g := range groups {
		sortEpisodes(g.Episodes)
		g.Split = groupEligibility(g.Episodes)
		if g.Split == "" {
			completeNatural++
		}
		result.Groups = append(result.Groups, *g)
	}
	slices.SortFunc(result.Groups, func(a, b group) int {
		if c := a.LastIntake.Compare(b.LastIntake); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	var assigned int
	for i := range result.Groups {
		g := &result.Groups[i]
		if g.Split != "" {
			continue
		}
		switch {
		case assigned < completeNatural*3/5:
			g.Split = "training"
		case assigned < completeNatural*4/5:
			g.Split = "calibration"
		default:
			g.Split = "holdout"
		}
		assigned++
		for j := range g.Episodes {
			e := &g.Episodes[j]
			e.History = precedingControls(result.Groups[:i], e.FeatureCutoff)
		}
	}
	return result, nil
}

func episodeID(a archive) string {
	pr := pullRequest{a.Snapshot.Provider, a.PR.Number}.key()
	return strings.Join([]string{
		pr, a.PR.Head, a.Base, a.BaselineSHA, a.CandidateSHA, a.Snapshot.Target, a.Snapshot.SnapshotRevision,
	}, "/")
}

func enrollmentDigest(e enrollment) (string, error) {
	e.CompletedAt = nil
	return jsonDigest(e)
}

func jsonDigest(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func reviewArchive(a archive) (episode, error) {
	id := episodeID(a)
	source := sourceEvidence{enrollment: a.enrollment}
	for _, row := range a.Checks {
		if row.Report != nil {
			source.Observations = append(source.Observations, row.observation)
		}
	}
	reviewed, err := buildArchive(source)
	if err != nil {
		return episode{}, fmt.Errorf("invalid archive %s: %w", id, err)
	}
	pinned, err := json.Marshal(a)
	if err != nil {
		return episode{}, err
	}
	rechecked, err := json.Marshal(reviewed)
	if err != nil {
		return episode{}, err
	}
	if string(pinned) != string(rechecked) {
		return episode{}, fmt.Errorf("archive %s does not match rechecked evidence", id)
	}
	enrollmentSHA256, err := enrollmentDigest(a.enrollment)
	if err != nil {
		return episode{}, err
	}
	e := episode{ID: id, EnrollmentSHA256: enrollmentSHA256, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(pinned)),
		Cohort: a.Lineage.Cohort, FeatureCutoff: a.Lineage.EnrolledAt, CompletedAt: a.CompletedAt,
		Exclusions: a.Exclusions, History: []string{},
	}
	pairs := make(map[string]bool)
	for _, item := range a.Snapshot.Obligations {
		pairs[strings.ToLower(a.Snapshot.Provider)+" → "+strings.ToLower(item.Registration.Consumer)] = true
	}
	e.Pairs = slices.Sorted(maps.Keys(pairs))
	return e, nil
}

func sortEpisodes(episodes []episode) {
	slices.SortFunc(episodes, func(a, b episode) int {
		if c := a.FeatureCutoff.Compare(b.FeatureCutoff); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func groupEligibility(episodes []episode) string {
	cohort := episodes[0].Cohort
	complete := true
	for _, e := range episodes {
		if e.Cohort != cohort {
			return "mixed cohorts"
		}
		complete = complete && len(e.Exclusions) == 0
	}
	if cohort != "natural" {
		return cohort
	}
	if !complete {
		return "excluded"
	}
	return ""
}

func precedingControls(groups []group, cutoff time.Time) []string {
	history := []string{}
	for _, g := range groups {
		if g.Split != "training" && g.Split != "calibration" {
			continue
		}
		for _, e := range g.Episodes {
			if e.CompletedAt.Before(cutoff) {
				history = append(history, e.ID)
			}
		}
	}
	return history
}

func holdoutCensus(frozen splitManifest, archives []archive) (census, error) {
	reviewed, err := buildSplit(archives)
	if err != nil {
		return census{}, err
	}
	// Older split manifests predate a separate enrollment-only digest.
	for i := range reviewed.Groups {
		for j := range reviewed.Groups[i].Episodes {
			if i < len(frozen.Groups) && j < len(frozen.Groups[i].Episodes) && frozen.Groups[i].Episodes[j].EnrollmentSHA256 == "" {
				reviewed.Groups[i].Episodes[j].EnrollmentSHA256 = ""
			}
		}
	}
	if !reflect.DeepEqual(frozen, reviewed) {
		return census{}, errors.New("archives do not match the frozen split")
	}
	byID := make(map[string]archive, len(archives))
	for _, a := range archives {
		byID[episodeID(a)] = a
	}

	var result census
	pairs := map[string]bool{}
	for _, g := range frozen.Groups {
		if g.Split != "holdout" {
			continue
		}
		result.CompleteHoldoutGroups++
		confirmed := false
		for _, e := range g.Episodes {
			confirmed = confirmed || slices.ContainsFunc(byID[e.ID].Checks, func(check archivedCheck) bool {
				return check.Finding == live.NewlyExposedFailure
			})
			for _, pair := range e.Pairs {
				pairs[pair] = true
			}
		}
		if confirmed {
			result.ConfirmedHoldoutGroups++
		}
	}
	result.HoldoutPairs = slices.Sorted(maps.Keys(pairs))
	result.CompleteGroupGap = max(0, minimumCompleteHoldoutGroups-result.CompleteHoldoutGroups)
	result.ConfirmedGroupGap = max(0, minimumConfirmedHoldoutGroups-result.ConfirmedHoldoutGroups)
	result.PairGap = max(0, minimumIndependentPairs-len(result.HoldoutPairs))
	return result, nil
}
