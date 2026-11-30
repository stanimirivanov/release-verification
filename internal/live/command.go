package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/stanimirivanov/release-verification/internal/registration"
)

type route struct {
	Owner    string   `json:"owner"`
	Consumer string   `json:"consumer"`
	Runner   string   `json:"runner"`
	Command  []string `json:"command"`
}

func decode(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON document")
	}
	return nil
}

func hexPin(s string) bool {
	decoded, err := hex.DecodeString(s)
	return err == nil && s == hex.EncodeToString(decoded)
}

func Run(args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("live", flag.ContinueOnError)
	store := f.String("store", "", "registry directory")
	provider := f.String("provider", "", "provider repository")
	target := f.String("target", "", "release target")
	evidence := f.String("evidence", "", "private retained runner observations directory")
	routes := f.String("routes", "", "operator-owned runner routes")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *store == "" || *routes == "" || *evidence == "" {
		return errors.New("live requires --store, --provider, --target, --routes and --evidence")
	}
	var input Input
	if err := decode(in, &input); err != nil {
		return err
	}
	if err := input.Validate(); err != nil {
		return err
	}
	receipt, snapshot, err := registration.Lookup(*store, *provider, *target, input.PR, input.Identity)
	if err != nil {
		return err
	}
	report, err := Collect(input, receipt, snapshot, *routes, *evidence)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

func (input Input) Validate() error {
	if input.Scenario != nil && (input.Scenario.Config == nil || len(input.Scenario.Start) == 0) {
		return errors.New("scenario requires effective configuration and starting conditions")
	}
	if (len(input.Base) != 40 && len(input.Base) != 64) || !hexPin(input.Base) || len(input.BaselineSHA) != 64 || !hexPin(input.BaselineSHA) || len(input.CandidateSHA) != 64 || !hexPin(input.CandidateSHA) {
		return errors.New("expected immutable PR base revision and two lowercase SHA-256 build digests")
	}
	return nil
}

// Collect runs one obligation from an already pinned population.
func Collect(input Input, receipt registration.Receipt, snapshot, routes, evidence string) (Report, error) {
	req := makeRequest(input, receipt, snapshot)
	command, err := runnerCommand(routes, receipt.Registration)
	if err != nil {
		return Report{}, err
	}
	var delivery []Attempt
	var transport string
	if len(command) == 0 {
		transport = "registered runner has no configured route"
	} else {
		delivery, err = invoke(command, req)
		if err != nil {
			transport = "runner unavailable or incomplete response"
		}
	}
	attempts, err := observations(evidence, req.RequestID, delivery)
	if err != nil {
		return Report{}, err
	}
	report := compare(req, attempts)
	report.Transport = transport
	return report, nil
}

func runnerCommand(path string, r registration.Registration) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var routes []route
	if err := decode(f, &routes); err != nil {
		return nil, err
	}
	var command []string
	for _, v := range routes {
		if v.Owner != r.Owner || v.Consumer != r.Consumer || v.Runner != r.Runner {
			continue
		}
		if command != nil || len(v.Command) == 0 || !filepath.IsAbs(v.Command[0]) {
			return nil, errors.New("invalid or duplicate registered runner route")
		}
		command = v.Command
	}
	return command, nil
}

func invoke(command []string, req Request) ([]Attempt, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.WaitDelay = time.Second
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	const maxResponse = 4 << 20
	// Close stdout on cancellation even when a runner child inherited the pipe.
	stop := context.AfterFunc(ctx, func() { pipe.Close() })
	defer stop()
	reply, err := io.ReadAll(io.LimitReader(pipe, maxResponse+1))
	if err != nil || len(reply) > maxResponse {
		cancel()
		pipe.Close()
	}
	waitErr := cmd.Wait()
	if err != nil || waitErr != nil || len(reply) > maxResponse {
		return nil, errors.New("runner response unavailable")
	}
	var result struct {
		Attempts []Attempt `json:"attempts"`
	}
	if err := decode(bytes.NewReader(reply), &result); err != nil {
		return nil, err
	}
	return result.Attempts, nil
}

// Retained revalidates the original request's ledger, including any later
// contradictory deliveries. Attempt and request identities stay intact.
func Retained(input Input, receipt registration.Receipt, originalSnapshot, evidence string) (Report, error) {
	req := makeRequest(input, receipt, originalSnapshot)
	attempts, err := observations(evidence, req.RequestID, nil)
	if err != nil {
		return Report{}, err
	}
	return compare(req, attempts), nil
}

func makeRequest(input Input, receipt registration.Receipt, snapshot string) Request {
	req := Request{Input: input, Snapshot: snapshot, Receipt: receipt}
	data, _ := json.Marshal(req)
	req.RequestID = fmt.Sprintf("%x", sha256.Sum256(data))
	return req
}
