package pilot

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	client "microcks.io/go-client"
	microcks "microcks.io/testcontainers-go"
)

const microcksImage = "quay.io/microcks/microcks-uber:1.16.0@sha256:0e487a792d542595fe718ec278d22ad9f5f954bb2d84446388d570ca4452b618"

func fileDigest(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func buildVariant(t *testing.T, ctx context.Context, command, variant string) (string, error) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), command)
	build := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-X main.variant="+variant, "-o", binary, "../cmd/"+command)
	if output, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build %s %s: %w: %s", command, variant, err, output)
	}
	return binary, nil
}

func startProvider(t *testing.T, ctx context.Context, variant string) (endpoint, digest string) {
	t.Helper()
	binary, err := buildVariant(t, ctx, "catalog", variant)
	if err != nil {
		t.Fatal(err)
	}
	sha, err := fileDigest(binary)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "-listen", "127.0.0.1:0")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line), sha
}

func portOf(t *testing.T, endpoint string) int {
	t.Helper()
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func checkSchema(t *testing.T, ctx context.Context, mc *microcks.MicrocksContainer, port int, valid bool) *client.TestResult {
	t.Helper()
	endpoint := fmt.Sprintf("http://host.testcontainers.internal:%d", port)
	result, err := mc.TestEndpoint(ctx, &client.TestRequest{ServiceId: "Catalog:1.0.0", RunnerType: client.TestRunnerTypeOPENAPISCHEMA, TestEndpoint: endpoint, Timeout: 10000})
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.InProgress || result.TestedEndpoint != endpoint || result.Success != valid || result.TestCaseResults == nil {
		t.Fatalf("unexpected conformance result: %+v", result)
	}
	cases := *result.TestCaseResults
	if len(cases) != 1 || cases[0].TestStepResults == nil || len(*cases[0].TestStepResults) != 2 {
		t.Fatalf("expected both listItems examples: %+v", cases)
	}
	remaining := map[string]bool{"first": true, "continuation": true}
	for _, step := range *cases[0].TestStepResults {
		if step.RequestName == nil || !remaining[*step.RequestName] {
			t.Fatal("missing or duplicate example name")
		}
		delete(remaining, *step.RequestName)
		if step.Success != valid || (!valid && (step.Message == nil || !strings.Contains(*step.Message, "required property 'items' not found"))) {
			details, _ := json.Marshal(step)
			t.Fatalf("unexpected schema step: %s", details)
		}
	}
	return result
}

func TestLiveConformance(t *testing.T) {
	for _, variant := range []string{"baseline", "candidate"} {
		t.Run(variant, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
			defer cancel()
			endpoint, build := startProvider(t, ctx, variant)
			trace, err := Observe(ctx, endpoint)
			if err != nil {
				t.Fatal(err)
			}
			assertSequence(t, variant, trace)
			port := portOf(t, endpoint)
			ports := []int{port}
			var malformed *httptest.Server
			if variant == "baseline" {
				malformed = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{}`)
				}))
				defer malformed.Close()
				ports = append(ports, portOf(t, malformed.URL))
			}
			contract := "catalog.openapi.yaml"
			mc, err := microcks.Run(ctx, microcksImage, microcks.WithMainArtifact(contract), microcks.WithHostAccessPorts(ports))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
				defer stop()
				if err := mc.Terminate(cleanup); err != nil {
					t.Error(err)
				}
			}()
			sha, err := fileDigest(contract)
			if err != nil {
				t.Fatal(err)
			}
			evidence := struct {
				Variant   string             `json:"variant"`
				Build     string             `json:"providerSHA256"`
				Contract  string             `json:"contractSHA256"`
				Image     string             `json:"microcksImage"`
				Exchanges []Exchange         `json:"exchanges"`
				Result    *client.TestResult `json:"conformance"`
				Control   *client.TestResult `json:"malformedControl,omitempty"`
			}{variant, build, sha, microcksImage, trace, checkSchema(t, ctx, mc, port, true), nil}
			if malformed != nil {
				evidence.Control = checkSchema(t, ctx, mc, portOf(t, malformed.URL), false)
			}
			if dir := os.Getenv("RV_EVIDENCE_DIR"); dir != "" {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				data, err := json.MarshalIndent(evidence, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, variant+".json"), append(data, '\n'), 0644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
