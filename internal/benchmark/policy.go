package benchmark

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/live"
)

const (
	dependencyArm = "declared-dependency"
	shapeArm      = "shape-sampling"
	recentArm     = "recent-failure"
	argusArm      = "argus"
	controlArm    = "full-control"
	maxDurationMS = 86400000
)

var armNames = []string{dependencyArm, shapeArm, recentArm, argusArm}
var capShares = []string{"25", "50", "75"}

type capabilityEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type shape struct {
	Operation      string `json:"operation,omitempty"`
	AssertionClass string `json:"assertionClass"`
}

type estimates struct {
	Source     string           `json:"source"`
	Checks     map[string]int64 `json:"checkMilliseconds"`
	Setup      map[string]int64 `json:"setupMilliseconds"`
	SelectorMS *int64           `json:"selectorMilliseconds"`
}

type policyInput struct {
	Episode    string     `json:"episode"`
	Enrollment enrollment `json:"enrollment"`
	policyFields
}

type policyFields struct {
	Source             string           `json:"source"`
	RecordedAt         time.Time        `json:"recordedAt"`
	WorkerClass        string           `json:"workerClass"`
	ChangedCapability  []string         `json:"changedCapabilities"`
	ChangedOperation   []string         `json:"changedOperations"`
	Edges              []capabilityEdge `json:"dependencyEdges"`
	Shapes             map[string]shape `json:"shapes"`
	Estimate           estimates        `json:"estimate"`
	DependencyDecision string           `json:"dependencyDecision"`
	Model              *modelInput      `json:"model,omitempty"`
}

type modelInput struct {
	Status   string         `json:"status"`
	Evidence *argusEvidence `json:"evidence,omitempty"`
}

type assertionIdentity struct {
	consumer  string
	revision  string
	assertion string
}

type preparedEpisode struct {
	policyInput
	checks       map[string]check
	capabilities map[string]string
	assertions   map[string]assertionIdentity
}

func preparePolicy(p policyInput, e splitEpisode) (preparedEpisode, error) {
	if p.Enrollment.CompletedAt != nil {
		return preparedEpisode{}, errors.New("schedule policy must contain enrollment only; completion time is control evidence")
	}
	if err := validateEnrollment(p.Enrollment); err != nil {
		return preparedEpisode{}, err
	}
	digest, err := enrollmentDigest(p.Enrollment)
	if err != nil {
		return preparedEpisode{}, err
	}
	if p.Episode != e.ID || digest != e.EnrollmentSHA256 || !p.Enrollment.Lineage.EnrolledAt.Equal(e.FeatureCutoff) {
		return preparedEpisode{}, errors.New("policy enrollment does not match the pinned split")
	}
	if !beforeCutoff(p.RecordedAt, e.FeatureCutoff) || p.WorkerClass == "" || strings.TrimSpace(p.Source) == "" ||
		(p.DependencyDecision != "eligible" && p.DependencyDecision != "full-control") {
		return preparedEpisode{}, errors.New("expected reviewed pre-cutoff policy, worker class and dependency decision")
	}
	checks, err := reconcile(p.Enrollment.Snapshot, p.Enrollment.Eligible)
	if err != nil {
		return preparedEpisode{}, err
	}
	prepared := preparedEpisode{policyInput: p, checks: checks,
		capabilities: make(map[string]string, len(checks)), assertions: make(map[string]assertionIdentity, len(checks))}
	for _, row := range p.Enrollment.Snapshot.Obligations {
		prepared.capabilities[row.Identity()] = row.Registration.Capability
		prepared.assertions[row.Identity()] = assertionIdentity{consumer: strings.ToLower(row.Registration.Consumer),
			revision: row.Registration.AssertionRevision, assertion: row.Registration.Assertion}
	}
	for id := range p.Shapes {
		if _, ok := checks[id]; !ok {
			return preparedEpisode{}, fmt.Errorf("shape outside eligible population: %q", id)
		}
	}
	for _, edge := range p.Edges {
		if edge.From == "" || edge.To == "" {
			return preparedEpisode{}, errors.New("declared dependency edge requires both capabilities")
		}
	}
	if err := validateEstimates(p.Estimate, checks); err != nil {
		return preparedEpisode{}, err
	}
	return prepared, nil
}

func validateEstimates(e estimates, checks map[string]check) error {
	if strings.TrimSpace(e.Source) == "" || e.SelectorMS == nil || *e.SelectorMS < 0 || *e.SelectorMS > maxDurationMS || len(e.Checks) != len(checks) {
		return errors.New("expected complete pre-cutoff check, setup and selector estimates")
	}
	used := map[string]bool{}
	for id, row := range checks {
		duration, exists := e.Checks[id]
		setup, known := e.Setup[row.Environment]
		if !exists || duration <= 0 || duration > maxDurationMS || !known || setup < 0 || setup > maxDurationMS {
			return fmt.Errorf("estimated costs missing or out of bounds for %q", id)
		}
		used[row.Environment] = true
	}
	if len(used) != len(e.Setup) {
		return errors.New("setup estimates include environments outside enrollment")
	}
	return nil
}

func orderPolicies(p preparedEpisode, history []string, controls map[string]archive) map[string][]string {
	optional := []string{}
	required := []string{}
	for _, id := range slices.Sorted(maps.Keys(p.checks)) {
		if *p.checks[id].Required {
			required = append(required, id)
		} else {
			optional = append(optional, id)
		}
	}
	orders := map[string][]string{
		dependencyArm: declaredOrder(p, optional),
		shapeArm:      shapeOrder(p, optional),
		recentArm:     recentOrder(p, optional, history, controls),
	}
	for arm, order := range orders {
		orders[arm] = append(order, required...)
	}
	return orders
}

func declaredOrder(p preparedEpisode, ids []string) []string {
	// Traverse the reverse declaration graph from each changed capability. A
	// breadth-first visit assigns the shortest declared dependency distance.
	dependents := map[string][]string{}
	for _, edge := range p.Edges {
		dependents[edge.To] = append(dependents[edge.To], edge.From)
	}
	distance := map[string]int{}
	queue := []string{}
	for _, changed := range p.ChangedCapability {
		if _, seen := distance[changed]; !seen {
			distance[changed] = 0
			queue = append(queue, changed)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, next := range dependents[queue[i]] {
			if _, seen := distance[next]; !seen {
				distance[next] = distance[queue[i]] + 1
				queue = append(queue, next)
			}
		}
	}
	priority := func(id string) int {
		name := p.capabilities[id]
		if name == "" {
			return len(distance)
		}
		if d, ok := distance[name]; ok {
			return d
		}
		return len(distance) + 1
	}
	ordered := slices.Clone(ids)
	slices.SortFunc(ordered, func(a, b string) int {
		if c := cmp.Compare(priority(a), priority(b)); c != 0 {
			return c
		}
		return compareCheckCost(p, a, b)
	})
	return ordered
}

type shapeGroup struct {
	operation, capability, class string
}

func shapeOrder(p preparedEpisode, ids []string) []string {
	groups := map[shapeGroup][]string{}
	matches := map[shapeGroup]bool{}
	unclassified := shapeGroup{}
	for _, id := range ids {
		definition := p.Shapes[id]
		key := unclassified
		if definition.AssertionClass != "" {
			if definition.Operation != "" {
				key = shapeGroup{operation: definition.Operation, class: definition.AssertionClass}
			} else if c := p.capabilities[id]; c != "" {
				key = shapeGroup{capability: c, class: definition.AssertionClass}
			}
		}
		groups[key] = append(groups[key], id)
		if key != unclassified && (slices.Contains(p.ChangedCapability, p.capabilities[id]) ||
			(key.operation != "" && slices.Contains(p.ChangedOperation, key.operation))) {
			matches[key] = true
		}
	}
	keys := slices.Collect(maps.Keys(groups))
	slices.SortFunc(keys, func(a, b shapeGroup) int {
		if matches[a] != matches[b] {
			if matches[a] {
				return -1
			}
			return 1
		}
		if a == b {
			return 0
		}
		if a == unclassified {
			return 1
		}
		if b == unclassified {
			return -1
		}
		if c := cmp.Compare(a.operation, b.operation); c != 0 {
			return c
		}
		if c := cmp.Compare(a.capability, b.capability); c != 0 {
			return c
		}
		return cmp.Compare(a.class, b.class)
	})
	ordered := make([]string, 0, len(ids))
	for index := 0; len(keys) > 0; index++ {
		next := keys[:0]
		for _, key := range keys {
			ordered = append(ordered, groups[key][index])
			if index+1 < len(groups[key]) {
				next = append(next, key)
			}
		}
		keys = next
	}
	return ordered
}

func recentOrder(p preparedEpisode, ids, history []string, controls map[string]archive) []string {
	latest := make(map[string]time.Time, len(ids))
	for _, ref := range history {
		a := controls[ref]
		if !strings.EqualFold(a.Snapshot.Provider, p.Enrollment.Snapshot.Provider) || a.Snapshot.Target != p.Enrollment.Snapshot.Target {
			continue
		}
		for _, row := range a.Checks {
			if row.Finding != live.NewlyExposedFailure {
				continue
			}
			registration := row.Report.Request.Receipt.Registration
			if current, ok := p.assertions[row.Identity]; ok && registration.AssertionRevision == current.revision &&
				registration.Assertion == current.assertion && a.CompletedAt.After(latest[row.Identity]) {
				latest[row.Identity] = *a.CompletedAt
			}
		}
	}
	ordered := slices.Clone(ids)
	slices.SortFunc(ordered, func(a, b string) int {
		if c := latest[b].Compare(latest[a]); c != 0 {
			return c
		}
		return compareCheckCost(p, a, b)
	})
	return ordered
}

func compareCheckCost(p preparedEpisode, a, b string) int {
	if c := cmp.Compare(p.Estimate.Checks[a], p.Estimate.Checks[b]); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}
