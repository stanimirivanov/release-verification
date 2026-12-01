package benchmark

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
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
	Census  census  `json:"census"`
}

type group struct {
	ID         string    `json:"id"`
	Split      string    `json:"split"`
	LastIntake time.Time `json:"lastIntake"`
	Episodes   []episode `json:"episodes"`
}

type episode struct {
	ID             string     `json:"id"`
	ArchiveSHA256  string     `json:"archiveSHA256"`
	Cohort         string     `json:"cohort"`
	FeatureCutoff  time.Time  `json:"featureCutoff"`
	CompletedAt    *time.Time `json:"completedAt,omitempty"`
	Pairs          []string   `json:"pairs"`
	ConfirmedBreak bool       `json:"confirmedBreak"`
	Exclusions     []string   `json:"exclusions"`
	History        []string   `json:"history"`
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
	result.Census = holdoutCensus(result.Groups)
	return result, nil
}

func reviewArchive(a archive) (episode, error) {
	pr := pullRequest{a.Snapshot.Provider, a.PR.Number}.key()
	id := strings.Join([]string{pr, a.PR.Head, a.Snapshot.Target, a.Snapshot.SnapshotRevision}, "/")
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
	e := episode{ID: id, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(pinned)),
		Cohort: a.Lineage.Cohort, FeatureCutoff: a.Lineage.EnrolledAt, CompletedAt: a.CompletedAt,
		Exclusions: a.Exclusions, History: []string{},
	}
	pairs := make(map[string]bool)
	for i, item := range a.Snapshot.Obligations {
		pairs[a.Snapshot.Provider+" → "+item.Registration.Consumer] = true
		e.ConfirmedBreak = e.ConfirmedBreak || a.Checks[i].Finding == "newly exposed failure"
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

func holdoutCensus(groups []group) census {
	var result census
	pairs := map[string]bool{}
	for _, g := range groups {
		if g.Split != "holdout" {
			continue
		}
		result.CompleteHoldoutGroups++
		confirmed := false
		for _, e := range g.Episodes {
			confirmed = confirmed || e.ConfirmedBreak
			for _, pair := range e.Pairs {
				pairs[pair] = true
			}
		}
		if confirmed {
			result.ConfirmedHoldoutGroups++
		}
	}
	result.HoldoutPairs = slices.Sorted(maps.Keys(pairs))
	result.CompleteGroupGap = max(0, 50-result.CompleteHoldoutGroups)
	result.ConfirmedGroupGap = max(0, 20-result.ConfirmedHoldoutGroups)
	result.PairGap = max(0, 2-len(result.HoldoutPairs))
	return result
}
