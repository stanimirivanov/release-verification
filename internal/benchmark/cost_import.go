package benchmark

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

type paidExport struct {
	Episode     string       `json:"episode"`
	Workflow    string       `json:"workflow"`
	WorkerClass string       `json:"workerClass"`
	Source      string       `json:"source"`
	Records     []paidRecord `json:"records"`
}

type paidRecord struct {
	component
	RecordID         string `json:"recordID"`
	SourceRecordID   string `json:"sourceRecordID,omitempty"`
	PaidMilliseconds *int64 `json:"paidMilliseconds"`
}

type component struct {
	Kind        string `json:"kind"`
	Producer    string `json:"producer,omitempty"`
	AttemptID   string `json:"attemptID,omitempty"`
	Environment string `json:"environment,omitempty"`
	Selector    string `json:"selector,omitempty"`
}

func (c component) String() string {
	switch c.Kind {
	case "attempt":
		return fmt.Sprintf("attempt %q/%q", c.Producer, c.AttemptID)
	case "setup":
		return fmt.Sprintf("setup %q", c.Environment)
	case "selector":
		return fmt.Sprintf("selector %q", c.Selector)
	default:
		return fmt.Sprintf("component kind %q", c.Kind)
	}
}

func runCostImport(in io.Reader, out io.Writer) error {
	var input struct {
		Archive     archive    `json:"archive"`
		Workflow    string     `json:"workflow"`
		WorkerClass string     `json:"workerClass"`
		Export      paidExport `json:"export"`
	}
	if err := decode(in, &input); err != nil {
		return err
	}
	result, err := reconcilePaidExport(input.Archive, input.Workflow, input.WorkerClass, input.Export)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func reconcilePaidExport(a archive, workflow, workerClass string, export paidExport) (costImport, error) {
	episode, err := reviewArchive(a)
	if err != nil {
		return costImport{}, err
	}
	if export.Episode != episode.ID || strings.TrimSpace(workflow) == "" || export.Workflow != workflow ||
		strings.TrimSpace(workerClass) == "" || export.WorkerClass != workerClass {
		return costImport{}, errors.New("paid export must match the archive episode and expected workflow and worker class")
	}
	if !evidenceDigest(export.Source) {
		return costImport{}, errors.New("paid export source must be the sha256 digest of retained owner evidence")
	}
	return importCosts(a, export)
}

type costImport struct {
	Archive archive       `json:"archive"`
	Costs   observedCosts `json:"costs"`
	Export  paidExport    `json:"export"`
	Gaps    []string      `json:"gaps"`
}

const overheadObservationIndex = -1

func importCosts(a archive, export paidExport) (costImport, error) {
	if a.PaidOverhead != nil {
		return costImport{}, errors.New("paid cost import requires an archive without paid overhead; use the original M2 archive")
	}
	result := costImport{
		Costs: observedCosts{Episode: export.Episode, Source: export.Source, WorkerClass: export.WorkerClass,
			Setup: map[string]*int64{}, Selectors: map[string]*int64{}},
		Export: export,
		Gaps:   []string{},
	}
	source := sourceEvidence{enrollment: a.enrollment}
	expected := []component{}
	observationIndexByComponent := map[component]int{}
	for _, row := range a.Checks {
		if len(row.RunnerCosts) != 0 {
			return costImport{}, errors.New("paid cost import requires an archive without runner costs; use the original M2 archive")
		}
		setup := component{Kind: "setup", Environment: row.Environment}
		if _, exists := observationIndexByComponent[setup]; !exists {
			observationIndexByComponent[setup] = overheadObservationIndex
			expected = append(expected, setup)
		}
		if row.Report == nil {
			continue
		}
		index := len(source.Observations)
		source.Observations = append(source.Observations, observation{Report: row.Report})
		for _, attempt := range row.Report.Attempts {
			if strings.TrimSpace(attempt.Producer) == "" || strings.TrimSpace(attempt.ID) == "" {
				continue
			}
			target := component{Kind: "attempt", Producer: attempt.Producer, AttemptID: attempt.ID}
			if previous, exists := observationIndexByComponent[target]; exists {
				if previous != index {
					return costImport{}, fmt.Errorf("ambiguous %s occurs in multiple M2 reports", target)
				}
				continue
			}
			observationIndexByComponent[target] = index
			expected = append(expected, target)
		}
	}
	for _, selector := range append(slices.Clone(armNames), controlArm) {
		target := component{Kind: "selector", Selector: selector}
		observationIndexByComponent[target] = overheadObservationIndex
		expected = append(expected, target)
	}

	slices.SortFunc(result.Export.Records, func(a, b paidRecord) int { return cmp.Compare(a.RecordID, b.RecordID) })
	records, err := matchPaidRecords(result.Export.Records, observationIndexByComponent)
	if err != nil {
		return costImport{}, err
	}
	for _, target := range expected {
		record, ok := records[target]
		switch {
		case !ok:
			result.Gaps = append(result.Gaps, fmt.Sprintf("paid cost missing for %s", target))
		case record.PaidMilliseconds == nil:
			result.Gaps = append(result.Gaps, fmt.Sprintf("paid cost unknown for %s in record %q", target, record.RecordID))
		}
		switch target.Kind {
		case "attempt":
			if record.PaidMilliseconds != nil {
				obs := &source.Observations[observationIndexByComponent[target]]
				obs.RunnerCosts = append(obs.RunnerCosts, runnerCost{Producer: target.Producer, AttemptID: target.AttemptID,
					PaidMilliseconds: record.PaidMilliseconds, Source: export.Source})
			}
		case "setup":
			result.Costs.Setup[target.Environment] = record.PaidMilliseconds
		case "selector":
			result.Costs.Selectors[target.Selector] = record.PaidMilliseconds
		}
	}
	result.Archive, err = buildArchive(source)
	if err != nil {
		return costImport{}, err
	}
	if _, _, err := tallyPaidControl(result.Archive, result.Costs, slices.Sorted(maps.Keys(result.Costs.Setup))); err != nil {
		return costImport{}, err
	}
	if err := recordPaidOverhead(&result.Archive, result.Costs); err != nil {
		return costImport{}, err
	}
	return result, nil
}

func recordPaidOverhead(a *archive, costs observedCosts) error {
	if costs.Episode != episodeID(*a) || !evidenceDigest(costs.Source) || strings.TrimSpace(costs.WorkerClass) == "" {
		return errors.New("paid overhead must match the archive episode and retained owner telemetry")
	}
	environments := make(map[string]bool)
	for _, row := range a.Checks {
		environments[row.Environment] = true
		for _, attempt := range row.RunnerCosts {
			if attempt.Source != costs.Source {
				return errors.New("paid overhead and attempt charges must come from the same owner telemetry")
			}
		}
	}
	setup, err := paidCostGaps("setup", slices.Sorted(maps.Keys(environments)), costs.Setup)
	if err != nil {
		return err
	}
	if _, err := paidCostGaps("selector", append(slices.Clone(armNames), controlArm), costs.Selectors); err != nil {
		return err
	}
	fullControlGap := len(setup) != 0 || costs.Selectors[controlArm] == nil
	if fullControlGap {
		a.Exclusions = append(a.Exclusions, "paid setup or full-control overhead incomplete")
		a.PaidOverhead = &costs
	}
	return nil
}

func matchPaidRecords(records []paidRecord, observationIndexByComponent map[component]int) (map[component]paidRecord, error) {
	matched := make(map[component]paidRecord, len(records))
	originals := make(map[string]paidRecord, len(records))
	for index, record := range records {
		if record.RecordID == "" || strings.TrimSpace(record.RecordID) != record.RecordID {
			return nil, errors.New("paid cost record requires an owner record ID")
		}
		if index > 0 && records[index-1].RecordID == record.RecordID {
			return nil, fmt.Errorf("duplicate paid record ID %q", record.RecordID)
		}
		if _, ok := observationIndexByComponent[record.component]; !ok {
			return nil, fmt.Errorf("unmatched paid record %q for %s", record.RecordID, record.component)
		}
		if prior, ok := matched[record.component]; ok {
			return nil, fmt.Errorf("ambiguous paid cost for %s in records %q and %q", record.component, prior.RecordID, record.RecordID)
		}
		if record.PaidMilliseconds != nil && *record.PaidMilliseconds < 0 {
			return nil, fmt.Errorf("negative paid milliseconds in record %q", record.RecordID)
		}
		original := record.SourceRecordID
		if original == "" {
			original = record.RecordID
		}
		if strings.TrimSpace(original) != original {
			return nil, fmt.Errorf("invalid original paid record ID %q", original)
		}
		if prior, ok := originals[original]; ok && (prior.hasPositiveCharge() || record.hasPositiveCharge()) {
			return nil, fmt.Errorf("ambiguous original paid record %q is shared by %q and %q", original, prior.RecordID, record.RecordID)
		}
		originals[original] = record
		matched[record.component] = record
	}
	return matched, nil
}

func (r paidRecord) hasPositiveCharge() bool {
	return r.PaidMilliseconds != nil && *r.PaidMilliseconds > 0
}
