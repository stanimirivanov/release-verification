// Run the Release Verification OpenAPI conformance assertion on exact upstream builds.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/pilot"
	"github.com/testcontainers/testcontainers-go"
	client "microcks.io/go-client"
	microcks "microcks.io/testcontainers-go"
)

const (
	producer = "microcks-conformance-ci"
	service  = "Catalog:1.0.0"
	strategy = client.TestRunnerTypeOPENAPISCHEMA
)

type build struct {
	Manifest string `json:"ociManifest"`
	Config   string `json:"dockerImageID"`
}

type fixture struct {
	CatalogVariant string `json:"catalogVariant"`
	ContractSHA    string `json:"contractSHA256"`
	MalformedBody  string `json:"malformedBody"`
}

func fileSHA(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func scenario(seed string) live.Scenario {
	return live.Scenario{
		Config: map[string]string{"service": service, "testRunner": string(strategy)},
		Start:  map[string]string{"fixtureSHA256": seed, "reset": "fresh Microcks and catalog endpoints"},
	}
}

type conformance struct {
	Valid     pilot.CatalogConformanceResult `json:"valid"`
	Malformed pilot.CatalogConformanceResult `json:"malformed"`
}

func observe(ctx context.Context, image, contract string, seed fixture) (out conformance, resultErr error) {
	valid := httptest.NewServer(pilot.Catalog(seed.CatalogVariant))
	defer valid.Close()
	malformed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, seed.MalformedBody)
	}))
	defer malformed.Close()
	validPort := valid.Listener.Addr().(*net.TCPAddr).Port
	malformedPort := malformed.Listener.Addr().(*net.TCPAddr).Port
	mc, err := microcks.Run(ctx, image, microcks.WithMainArtifact(contract), microcks.WithHostAccessPorts([]int{validPort, malformedPort}))
	if err != nil {
		return out, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, mc.Terminate(cleanup, testcontainers.StopTimeout(2*time.Second)))
	}()
	observed, err := mc.Inspect(ctx)
	if err != nil {
		return out, err
	}
	if observed.Image != image {
		return out, fmt.Errorf("container ran image %s, expected %s", observed.Image, image)
	}
	for _, check := range []struct {
		port  int
		valid bool
		out   *pilot.CatalogConformanceResult
	}{{validPort, true, &out.Valid}, {malformedPort, false, &out.Malformed}} {
		endpoint := fmt.Sprintf("http://host.testcontainers.internal:%d", check.port)
		test, err := mc.TestEndpoint(ctx, &client.TestRequest{ServiceId: service, RunnerType: strategy, TestEndpoint: endpoint, Timeout: 10000})
		if err != nil {
			return out, err
		}
		*check.out, err = pilot.ObserveCatalogConformance(test, endpoint, check.valid)
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func run() error {
	base := flag.String("baseline", "", "local baseline Docker image ID")
	candidate := flag.String("candidate", "", "local candidate Docker image ID")
	contract := flag.String("contract", "", "pinned OpenAPI catalog artifact")
	seedFile := flag.String("seed", "", "pinned catalog fixture descriptor")
	provenanceFile := flag.String("provenance", "", "pinned upstream build identity crosswalk")
	describe := flag.Bool("describe-scenario", false, "validate the fixture and print its scenario")
	flag.Parse()
	data, err := os.ReadFile(*seedFile)
	if err != nil {
		return err
	}
	var seed fixture
	if err := json.Unmarshal(data, &seed); err != nil {
		return err
	}
	contractSHA, err := fileSHA(*contract)
	if err != nil {
		return err
	}
	if contractSHA != seed.ContractSHA || seed.CatalogVariant != "candidate" || seed.MalformedBody != "{}" {
		return errors.New("invalid Catalog conformance fixture")
	}
	setup := scenario(fmt.Sprintf("%x", sha256.Sum256(data)))
	if *describe {
		return json.NewEncoder(os.Stdout).Encode(setup)
	}

	var req live.Request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	revision, err := fileSHA(self)
	if err != nil {
		return err
	}
	reg := req.Receipt.Registration
	if reg.Runner != producer || reg.ConsumerRevision != revision || reg.AssertionRevision != revision ||
		req.Scenario == nil || !reflect.DeepEqual(*req.Scenario, setup) {
		return errors.New("runner or conformance scenario does not match enrollment")
	}
	provenance, err := os.ReadFile(*provenanceFile)
	if err != nil {
		return err
	}
	var builds struct {
		Baseline  build `json:"baseline"`
		Candidate build `json:"candidate"`
	}
	if err := json.Unmarshal(provenance, &builds); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 105*time.Second)
	defer cancel()
	docker, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		return err
	}
	defer docker.Close()
	var attempts []live.Attempt
	for _, side := range []struct {
		name, image, expected string
		build                 build
	}{{"baseline", *base, req.BaselineSHA, builds.Baseline}, {"candidate", *candidate, req.CandidateSHA, builds.Candidate}} {
		attempt := live.Attempt{RequestID: req.RequestID, Producer: producer, ID: rand.Text(), Side: side.name,
			Mode: "live", Consumer: revision, Assertion: revision, Outcome: "interrupted"}
		info, err := docker.ImageInspect(ctx, side.image)
		if err == nil {
			attempt.ProviderSHA = strings.TrimPrefix(info.ID, "sha256:")
			if info.ID == side.build.Manifest || info.ID == side.build.Config {
				attempt.ProviderSHA = strings.TrimPrefix(side.build.Manifest, "sha256:")
			}
			if attempt.ProviderSHA == side.expected && info.Os == "linux" && info.Architecture == "amd64" {
				out, err := observe(ctx, info.ID, *contract, seed)
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s conformance: %v\n", side.name, err)
				} else {
					attempt.Config, attempt.Start, attempt.Output = setup.Config, setup.Start, out
					attempt.Outcome = "failed"
					if out.Valid.Agrees && out.Malformed.Agrees {
						attempt.Outcome = "passed"
					}
				}
			}
		}
		attempts = append(attempts, attempt)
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
