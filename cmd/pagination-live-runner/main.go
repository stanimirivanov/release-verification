// Command pagination-live-runner is the consumer-side adapter for the synthetic M1 matrix.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/pilot"
)

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Each invocation starts a fresh M1 provider whose catalog is seeded on startup.
func observe(ctx context.Context, provider, client string) (*pilot.ConsumerOutput, error) {
	cmd := exec.CommandContext(ctx, provider, "-listen", "127.0.0.1:0")
	cmd.Env = []string{}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	endpoint, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		return nil, err
	}
	consumer := exec.CommandContext(ctx, client, "-endpoint", strings.TrimSpace(endpoint))
	consumer.Env = []string{}
	data, err := consumer.Output()
	if err != nil {
		return nil, err
	}
	var result pilot.ConsumerOutput
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func run() error {
	producer := flag.String("producer", "", "registered runner identity")
	client := flag.String("consumer", "", "pinned consumer binary")
	base := flag.String("baseline", "", "baseline binary")
	candidate := flag.String("candidate", "", "candidate binary")
	flag.Parse()
	var req live.Request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	assertion, err := fileSHA(self)
	if err != nil {
		return err
	}
	consumer, err := fileSHA(*client)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var attempts []live.Attempt
	for _, side := range []struct{ name, path, pin string }{{"baseline", *base, req.BaselineSHA}, {"candidate", *candidate, req.CandidateSHA}} {
		provider, err := fileSHA(side.path)
		if err != nil {
			return err
		}
		a := live.Attempt{RequestID: req.RequestID, Producer: *producer, ID: rand.Text(), Side: side.name, Mode: "live", ProviderSHA: provider, Consumer: consumer, Assertion: assertion, Outcome: "interrupted"}
		reg := req.Receipt.Registration
		if provider == side.pin && consumer == reg.ConsumerRevision && assertion == reg.AssertionRevision && *producer == reg.Runner {
			out, err := observe(ctx, side.path, *client)
			if err == nil {
				a.Outcome = pilot.PaginationAssertion(out)
				if a.Outcome != "interrupted" {
					a.Output = out
					a.Config = map[string]string{"category": "selected"}
					a.Start = map[string]string{"seed": "A=other,B=selected", "reset": "fresh catalog process"}
				}
			}
		}
		attempts = append(attempts, a)
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Attempts []live.Attempt `json:"attempts"`
	}{attempts})
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
