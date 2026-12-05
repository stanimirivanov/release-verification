package benchmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
)

const orderedRequestVersion = "argus.dev/predictive-ordered-schedule-request/v1"
const orderedScheduleVersion = "argus.dev/predictive-ordered-schedule/v1"

type schedulerProvenance struct {
	ProducerRevision string `json:"producerRevision"`
	RequestVersion   string `json:"requestVersion"`
	ResponseVersion  string `json:"responseVersion"`
}

func (p schedulerProvenance) valid() bool {
	return gitRevision(p.ProducerRevision) && p.RequestVersion == orderedRequestVersion && p.ResponseVersion == orderedScheduleVersion
}

type schedulerConfig struct {
	schedulerProvenance
	Executable string `json:"executable"`
	SHA256     string `json:"sha256"`
	TimeoutMS  int64  `json:"timeoutMilliseconds"`
}

type scheduledCheck struct {
	ID            string   `json:"id"`
	Environment   string   `json:"environment"`
	DurationMS    int64    `json:"durationMs"`
	Required      bool     `json:"required"`
	Prerequisites []string `json:"prerequisites"`
}

type scheduledEnvironment struct {
	ID      string `json:"id"`
	SetupMS int64  `json:"setupMs"`
}

type scheduleRequest struct {
	APIVersion       string                 `json:"apiVersion"`
	BudgetMS         int64                  `json:"budgetMs"`
	OverheadMS       int64                  `json:"overheadMs"`
	ForceFullControl bool                   `json:"forceFullControl"`
	Environments     []scheduledEnvironment `json:"environments"`
	Checks           []scheduledCheck       `json:"checks"`
	Order            []string               `json:"order"`
}

type scheduledStep struct {
	ID      string `json:"id"`
	Reason  string `json:"reason"`
	StartMS int64  `json:"startMs"`
	EndMS   int64  `json:"endMs"`
}

type orderedSchedule struct {
	APIVersion     string          `json:"apiVersion"`
	Mode           string          `json:"mode"`
	FallbackReason string          `json:"fallbackReason,omitempty"`
	Order          []string        `json:"order"`
	RequiredIDs    []string        `json:"requiredIds"`
	OmittedIDs     []string        `json:"omittedIds"`
	Selected       []scheduledStep `json:"selected"`
	EstimatedMS    int64           `json:"estimatedDurationMs"`
	OverBudget     bool            `json:"overBudget"`
}

type scheduler struct {
	path    string
	digest  string
	timeout time.Duration
}

func pinScheduler(config schedulerConfig) (scheduler, func(), error) {
	if !config.schedulerProvenance.valid() || !sha256Text(config.SHA256) {
		return scheduler{}, nil, errors.New("scheduler needs a pinned Argus producer revision, interface versions and SHA-256")
	}
	if !filepath.IsAbs(config.Executable) || config.TimeoutMS <= 0 || config.TimeoutMS > 60000 {
		return scheduler{}, nil, errors.New("scheduler needs an absolute local path, SHA-256 and timeout of at most 60 seconds")
	}
	path, cleanup, err := pinBenchmarkExecutable(config.Executable, config.SHA256, "scheduler")
	if err != nil {
		return scheduler{}, nil, err
	}
	return scheduler{path: path, digest: config.SHA256, timeout: time.Duration(config.TimeoutMS) * time.Millisecond}, cleanup, nil
}

func pinBenchmarkExecutable(path, expected, kind string) (string, func(), error) {
	binary, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer binary.Close()
	info, err := binary.Stat()
	const maximumSize = 128 << 20
	if err != nil || !info.Mode().IsRegular() || info.Size() > maximumSize {
		return "", nil, errors.New(kind + " needs a regular executable no larger than 128 MiB")
	}
	dir, err := os.MkdirTemp("", "rv-argus-executable-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	file, err := os.OpenFile(filepath.Join(dir, "predictive"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(binary, maximumSize+1))
	if err := errors.Join(copyErr, file.Close()); err != nil {
		cleanup()
		return "", nil, err
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if size > maximumSize || digest != expected {
		cleanup()
		return "", nil, errors.New(kind + " binary does not match pinned SHA-256")
	}
	return file.Name(), cleanup, nil
}

func makeScheduleRequest(p preparedEpisode, order []string, capMS int64, fullControl bool) scheduleRequest {
	request := scheduleRequest{APIVersion: orderedRequestVersion, BudgetMS: capMS, OverheadMS: *p.Estimate.SelectorMS,
		Order: append([]string{}, order...), ForceFullControl: fullControl, Checks: []scheduledCheck{}, Environments: []scheduledEnvironment{}}
	for _, id := range slices.Sorted(maps.Keys(p.Estimate.Setup)) {
		request.Environments = append(request.Environments, scheduledEnvironment{ID: id, SetupMS: p.Estimate.Setup[id]})
	}
	for _, id := range slices.Sorted(maps.Keys(p.checks)) {
		check := p.checks[id]
		prerequisites := append([]string{}, check.Prerequisites...)
		slices.Sort(prerequisites)
		request.Checks = append(request.Checks, scheduledCheck{ID: id, Environment: check.Environment,
			DurationMS: p.Estimate.Checks[id], Required: *check.Required, Prerequisites: slices.Compact(prerequisites)})
	}
	return request
}

func (s scheduler) schedule(p preparedEpisode, order []string, capMS int64, fullControl bool) (orderedSchedule, error) {
	request := makeScheduleRequest(p, order, capMS, fullControl)
	data, err := json.Marshal(request)
	if err != nil {
		return orderedSchedule{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.path)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(data)
	var output scheduleOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return orderedSchedule{}, fmt.Errorf("Argus ordered scheduler: %w", ctx.Err())
		}
		return orderedSchedule{}, fmt.Errorf("Argus ordered scheduler failed: %w", err)
	}
	var result orderedSchedule
	if err := decode(&output.Buffer, &result); err != nil {
		return orderedSchedule{}, fmt.Errorf("invalid Argus ordered schedule: %w", err)
	}
	if err := verifySchedule(request, result, p.checks); err != nil {
		return orderedSchedule{}, err
	}
	return result, nil
}

type scheduleOutput struct{ bytes.Buffer }

func (b *scheduleOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 16<<20 {
		return 0, errors.New("Argus ordered scheduler output exceeds 16 MiB")
	}
	return b.Buffer.Write(p)
}

func verifySchedule(req scheduleRequest, result orderedSchedule, checks map[string]check) error {
	invalid := errors.New("Argus ordered schedule does not match the reviewed portfolio")
	if result.APIVersion != orderedScheduleVersion || result.OverBudget != (result.EstimatedMS > req.BudgetMS) ||
		result.Order == nil || result.RequiredIDs == nil || result.OmittedIDs == nil || result.Selected == nil ||
		!slices.Equal(req.Order, result.Order) {
		return invalid
	}
	full := result.Mode == "full-control"
	switch result.Mode {
	case "portfolio":
		if result.OverBudget || req.ForceFullControl || result.FallbackReason != "" {
			return invalid
		}
	case "required-over-budget":
		if !result.OverBudget || req.ForceFullControl || result.FallbackReason != "" ||
			len(result.RequiredIDs) == 0 || len(result.Selected) != len(result.RequiredIDs) {
			return invalid
		}
	case "overhead-over-budget":
		if req.OverheadMS <= req.BudgetMS || req.ForceFullControl || result.FallbackReason != "" ||
			len(result.RequiredIDs) != 0 || len(result.Selected) != 0 {
			return invalid
		}
	case "full-control":
		if len(result.OmittedIDs) != 0 || (req.ForceFullControl && result.FallbackReason != "abstention") ||
			(!req.ForceFullControl && result.FallbackReason != "optimizer-limit") {
			return invalid
		}
	default:
		return invalid
	}
	mandatory := requiredClosure(checks)
	wantRequired := slices.Sorted(maps.Keys(mandatory))
	if full {
		wantRequired = slices.Sorted(maps.Keys(checks))
	}
	if !slices.Equal(wantRequired, result.RequiredIDs) {
		return invalid
	}
	setup, durations := map[string]int64{}, map[string]int64{}
	for _, env := range req.Environments {
		setup[env.ID] = env.SetupMS
	}
	for _, check := range req.Checks {
		durations[check.ID] = check.DurationMS
	}
	elapsed := req.OverheadMS
	covered, used := map[string]bool{}, map[string]bool{}
	for index, step := range result.Selected {
		row, known := checks[step.ID]
		if !known || covered[step.ID] || mandatory[step.ID] != (index < len(mandatory)) {
			return invalid
		}
		if full && step.Reason != "fallback" || !full &&
			(step.Reason != "dependency" && step.Reason != "required" && step.Reason != "ranked" ||
				step.Reason == "required" && !*row.Required || step.Reason == "ranked" && mandatory[step.ID]) {
			return invalid
		}
		for _, prerequisite := range row.Prerequisites {
			if !covered[prerequisite] {
				return invalid
			}
		}
		if !used[row.Environment] {
			elapsed += setup[row.Environment]
			used[row.Environment] = true
		}
		if step.StartMS != elapsed || step.EndMS != elapsed+durations[step.ID] {
			return invalid
		}
		elapsed = step.EndMS
		covered[step.ID] = true
	}
	for _, id := range result.OmittedIDs {
		if _, ok := checks[id]; !ok || covered[id] || mandatory[id] {
			return invalid
		}
		covered[id] = true
	}
	if len(covered) != len(checks) || elapsed != result.EstimatedMS {
		return invalid
	}
	return nil
}

func requiredClosure(checks map[string]check) map[string]bool {
	closure := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if closure[id] {
			return
		}
		closure[id] = true
		for _, prerequisite := range checks[id].Prerequisites {
			visit(prerequisite)
		}
	}
	for id, row := range checks {
		if *row.Required {
			visit(id)
		}
	}
	return closure
}
