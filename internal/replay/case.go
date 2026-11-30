// Package replay verifies a published case through the consumer's pinned executable.
package replay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

var (
	repository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	commit     = regexp.MustCompile(`^[a-f0-9]{40}$`)
	digest     = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type Observation struct {
	Outcome string `json:"outcome"`
	Output  any    `json:"output"`
}

type Pair struct {
	Baseline  Observation `json:"baseline"`
	Candidate Observation `json:"candidate"`
}

func (p Pair) Complete() bool {
	for _, o := range []Observation{p.Baseline, p.Candidate} {
		if (o.Outcome != "passed" && o.Outcome != "failed") || o.Output == nil {
			return false
		}
	}
	return true
}

// ObservationDigest compares the owner-defined results, independent of JSON key order.
func (p Pair) ObservationDigest() string {
	raw, _ := json.Marshal(p)
	var canonical any
	if Decode(bytes.NewReader(raw), &canonical) != nil {
		return ""
	}
	raw, _ = json.Marshal(canonical)
	return SHA256(raw)
}

type Reference struct {
	Repository     string `json:"repository"`
	Commit         string `json:"commit"`
	BundleSHA      string `json:"bundleSHA256"`
	RunnerSHA      string `json:"runnerSHA256"`
	ObservationSHA string `json:"observationsSHA256"`
	Assessment     string `json:"assessmentRevision,omitempty"`
	LiveFinding    string `json:"liveFinding,omitempty"`
}

func (r Reference) Valid() bool {
	return repository.MatchString(r.Repository) && commit.MatchString(r.Commit) &&
		digest.MatchString(r.BundleSHA) && digest.MatchString(r.RunnerSHA) && digest.MatchString(r.ObservationSHA)
}

func (r Reference) URL() string {
	return fmt.Sprintf("https://github.com/%s/blob/%s/replay-case.json", r.Repository, r.Commit)
}

func SHA256(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func Decode(r io.Reader, dst any) error {
	d := json.NewDecoder(r)
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected exactly one JSON value")
	}
	return nil
}

type limitedOutput struct {
	buf bytes.Buffer
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 1<<20 {
		return 0, errors.New("replay runner response exceeds limit")
	}
	return b.buf.Write(p)
}

func Run(args []string) (result error) {
	f := flag.NewFlagSet("replay-case", flag.ContinueOnError)
	refPath := f.String("reference", "", "authorized assessment replay reference")
	bundle := f.String("bundle", "", "pinned replay-case.json")
	runner := f.String("runner", "", "locally authorized consumer executable")
	out := f.String("out", "", "replay report path")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *refPath == "" || *bundle == "" || *runner == "" || *out == "" {
		return errors.New("replay-case requires --reference, --bundle, --runner and --out")
	}
	report := struct {
		Status       string `json:"status"`
		Agreement    string `json:"replayAgreement"`
		Assessment   string `json:"assessmentRevision,omitempty"`
		LiveFinding  string `json:"liveFinding,omitempty"`
		Conformance  string `json:"providerConformance"`
		Observations *Pair  `json:"observations,omitempty"`
	}{Status: "incomplete", Agreement: "unavailable", Conformance: "not evaluated"}
	defer func() {
		data, err := json.MarshalIndent(report, "", "  ")
		if err == nil {
			err = os.WriteFile(*out, append(data, '\n'), 0600)
		}
		result = errors.Join(result, err)
	}()
	var r Reference
	data, err := readInput(*refPath, 16<<10)
	if err != nil {
		return err
	}
	if Decode(bytes.NewReader(data), &r) != nil || !r.Valid() || !digest.MatchString(r.Assessment) ||
		r.LiveFinding != "newly exposed failure" {
		return errors.New("invalid published replay reference")
	}
	report.Assessment, report.LiveFinding = r.Assessment, r.LiveFinding
	data, err = readInput(*bundle, 8<<20)
	if err != nil || SHA256(data) != r.BundleSHA || !json.Valid(data) {
		return errors.New("invalid replay bundle or digest mismatch")
	}
	path, err := filepath.Abs(*runner)
	if err != nil {
		return err
	}
	runnerDigest, err := hashFile(path)
	if err != nil || runnerDigest != r.RunnerSHA {
		return errors.New("replay runner digest mismatch")
	}
	// The executable is supplied by the consumer's CI, never by the artifact.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--replay")
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(data)
	var response limitedOutput
	cmd.Stdout = &response
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("consumer replay runner unavailable: %w", err)
	}
	var observed Pair
	if Decode(&response.buf, &observed) != nil || !observed.Complete() {
		return errors.New("incomplete replay observations")
	}
	report.Observations = &observed
	if observed.ObservationDigest() != r.ObservationSHA {
		report.Agreement = "disagreed"
		return errors.New("replay observations differ from the live finding")
	}
	report.Status, report.Agreement = "verified", "agreed"
	return nil
}

func readInput(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("replay input exceeds limit")
	}
	return data, err
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
