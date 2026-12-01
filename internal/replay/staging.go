package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

const (
	stagingService  = "StagingCapture"
	stagingVersion  = "1.0.0"
	stagingMockPath = "/rest/" + stagingService + "/" + stagingVersion
	stagingExample  = "2000-01-01T00:00:00Z"

	stagingHTTPFlag   = "--staging-replay-endpoint"
	stagingVerifyFlag = "--staging-verify"
)

type stagingProtocol string

const (
	stagingHTTP         stagingProtocol = "http"
	stagingVerifiedBody stagingProtocol = "verified-microcks-body"
)

type stagingReport struct {
	Status            string           `json:"status"`
	Stage             string           `json:"stage"`
	Agreement         string           `json:"replayAgreement"`
	AgreementBasis    string           `json:"agreementBasis,omitempty"`
	ReplayProtocol    stagingProtocol  `json:"replayProtocol,omitempty"`
	BundleSHA         string           `json:"bundleSHA256,omitempty"`
	HARSHA256         string           `json:"harSHA256,omitempty"`
	ProviderSHA       string           `json:"providerBuildSHA256,omitempty"`
	ReaderRevision    string           `json:"readerRevision,omitempty"`
	AssertionRevision string           `json:"assertionRevision,omitempty"`
	MicrocksImage     string           `json:"microcksImage,omitempty"`
	TraversalID       string           `json:"traversalID,omitempty"`
	Snapshot          *stagingSnapshot `json:"snapshot,omitempty"`
	ReplayStartedAt   time.Time        `json:"replayStartedAt"`
	LiveOutcome       string           `json:"liveOutcome,omitempty"`
	LiveObservation   string           `json:"liveObservationSHA256,omitempty"`
	Observation       *Observation     `json:"observation,omitempty"`
	RecordedTimes     []string         `json:"recordedValidationTimes,omitempty"`
	ValidationTimes   []string         `json:"validationTimes,omitempty"`
	ResponseSHA       string           `json:"responseSHA256,omitempty"`
	UnmatchedStatuses map[string]int   `json:"unmatchedStatuses,omitempty"`
}

type replayClock struct {
	ValidationTimes []string `json:"validationTimes"`
}

type stagingObservation struct {
	replayClock
	Observation Observation `json:"observation"`
}

func RunStaging(args []string) (result error) {
	f := flag.NewFlagSet("replay-staging", flag.ContinueOnError)
	bundlePath := f.String("bundle", "", "staging replay bundle")
	expectedSHA := f.String("sha256", "", "expected replay bundle SHA-256")
	runner := f.String("runner", "", "locally authorized replay executable")
	out := f.String("out", "", "replay report path")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *bundlePath == "" || !digest.MatchString(*expectedSHA) || *runner == "" || *out == "" {
		return errors.New("replay-staging requires --bundle, --sha256, --runner and --out")
	}
	if err := distinctOutput(*out, *bundlePath, *runner); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report := stagingReport{
		Status: "incomplete", Stage: "bundle identity", Agreement: "unavailable",
		BundleSHA: *expectedSHA, ReplayStartedAt: time.Now().UTC(),
	}
	if err := filestate.Write(*out, report); err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, filestate.Write(*out, report))
	}()

	data, err := readInput(*bundlePath, 8<<20)
	if err != nil || SHA256(data) != *expectedSHA {
		return errors.New("staging replay bundle digest mismatch or bundle unreadable")
	}
	report.Stage = "bundle validation"
	var bundle stagingBundle
	if decodeStaging(data, &bundle) != nil {
		return errors.New("invalid staging replay bundle JSON")
	}
	exchange, err := validateStagingBundle(bundle)
	if err != nil {
		return err
	}
	source := bundle.Traversal
	report.HARSHA256, report.ProviderSHA = source.HARSHA256, source.ProviderSHA
	report.ReaderRevision, report.AssertionRevision = source.ReaderRevision, source.Assertion
	report.LiveOutcome, report.TraversalID = source.Outcome, source.TraversalID
	report.Snapshot, report.MicrocksImage = &source.Snapshot, bundle.Image
	report.LiveObservation, report.RecordedTimes = source.ObservationSHA, source.ValidationTimes
	report.AgreementBasis = "outcome"
	if source.ObservationSHA != "" {
		report.AgreementBasis = "full-observation"
	}
	report.Stage = "snapshot expiry"
	if !report.ReplayStartedAt.After(exchange.expires) {
		return errors.New("replay must start after the original snapshot expiry")
	}

	report.Stage = "runner identity"
	scratch, err := os.MkdirTemp("", "rv-staging-replay-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	executable := filepath.Join(scratch, "runner")
	if err := pinExecutable(*runner, executable, source.ReaderRevision); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	report.Stage = "runner replay protocol"
	protocol, err := detectStagingProtocol(ctx, executable)
	if err != nil {
		return err
	}
	report.ReplayProtocol = protocol

	report.Stage = "Microcks startup and import"
	artifacts, err := stagingArtifacts(bundle.Matching, exchange)
	if err != nil {
		return err
	}
	err = microcksfixture.RunIsolated(ctx, artifacts, func(client *http.Client, host string) error {
		endpoint := host + stagingMockPath + bundle.Matching.Path
		report.Stage = "Microcks request matching"
		statuses, err := checkMicrocksMatching(ctx, client, endpoint)
		report.UnmatchedStatuses = statuses
		if err != nil {
			return err
		}

		report.Stage = "reader replay"
		observed, responseSHA, err := replayStagingPage(ctx, protocol, client, endpoint, executable, bundle.Matching,
			exchange.body, source.ValidationTimes)
		report.ResponseSHA = responseSHA
		if err != nil {
			return err
		}
		report.Observation, report.ValidationTimes = &observed.Observation, observed.ValidationTimes
		report.Stage = "observation agreement"
		if observed.Observation.Outcome != source.Outcome ||
			(source.ObservationSHA != "" && observationSHA(observed.Observation) != source.ObservationSHA) {
			report.Agreement = "disagreed"
			return errors.New("offline observation differs from the live observation")
		}
		report.Agreement = "agreed"
		report.Stage = "Microcks cleanup"
		return nil
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report.Status, report.Stage = "verified", "complete"
	return nil
}

func detectStagingProtocol(ctx context.Context, runner string) (stagingProtocol, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := stagingRunnerCommand(ctx, runner, "--help")
	var help limitedOutput
	cmd.Stdout, cmd.Stderr = &help, &help
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("read staging replay runner synopsis: %w", err)
	}

	synopsis, _, _ := strings.Cut(help.buf.String(), "\n")
	synopsis, ok := strings.CutPrefix(synopsis, "usage: performance-catalog-pilot ")
	if !ok {
		return "", errors.New("unrecognized staging replay runner synopsis")
	}
	options := strings.FieldsFunc(synopsis, func(r rune) bool {
		return strings.ContainsRune(" \t[]|", r)
	})
	if slices.Contains(options, stagingHTTPFlag) {
		return stagingHTTP, nil
	}
	if slices.Contains(options, stagingVerifyFlag) {
		return stagingVerifiedBody, nil
	}
	return "", errors.New("pinned runner does not advertise a staging replay protocol")
}

func pinExecutable(source, target, expected string) error {
	info, err := os.Stat(source)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return errors.New("replay runner is not an executable regular file")
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0500)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, input)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return err
	}
	sha, err := hashFile(target)
	if err != nil || sha != expected {
		return errors.New("replay runner digest mismatch")
	}
	return nil
}

func stagingArtifacts(matching requestMatch, exchange stagingExchange) ([]microcksfixture.Artifact, error) {
	// This minimal OpenAPI document supplies Microcks with a service and route.
	// The provider's recorded response and the real consumer own the payload.
	contract, err := json.Marshal(map[string]any{
		"openapi": "3.0.3", "info": map[string]string{"title": stagingService, "version": stagingVersion},
		"paths": map[string]any{
			matching.Path: map[string]any{
				"get": map[string]any{"responses": map[string]any{
					"200": map[string]any{"description": "Captured response", "content": map[string]any{
						jsonMediaType: map[string]any{"schema": map[string]string{"type": "object"}},
					}},
				}},
			},
		},
	})
	if err != nil {
		return nil, err
	}

	exchange.startedAt = stagingExample
	har := recorderHAR(exchange, matching)
	har["log"].(map[string]any)["comment"] = "microcksId: " + stagingService + ":" + stagingVersion
	examples, err := json.Marshal(har)
	if err != nil {
		return nil, err
	}

	// Generate only the fixed dispatcher from the validated matching policy.
	dispatcher := fmt.Sprintf(`apiVersion: mocks.microcks.io/v1alpha1
kind: APIMetadata
metadata:
  name: %s
  version: %s
operations:
  '%s %s':
    dispatcher: GROOVY
    dispatcherRules: |-
      def request = mockRequest.getRequest()
      if (request.getMethod() != "%s" || request.getRequestURI() != "%s" ||
          request.getQueryString() != null || request.getContentLengthLong() > 0) return "uncaptured"
      return "%s"
`, stagingService, stagingVersion, matching.Method, matching.Path, matching.Method, stagingMockPath+matching.Path, stagingExample)
	return []microcksfixture.Artifact{
		{Name: "staging.openapi.json", Data: contract, Main: true},
		{Name: "staging.har", Data: examples},
		{Name: "staging-metadata.yaml", Data: []byte(dispatcher)},
	}, nil
}

func checkMicrocksMatching(ctx context.Context, client *http.Client, endpoint string) (map[string]int, error) {
	statuses := make(map[string]int)
	for _, control := range []struct{ name, method, suffix string }{
		{"unknownCursor", http.MethodGet, "?cursor=unknown"},
		{"emptyCursor", http.MethodGet, "?cursor="},
		{"extraQuery", http.MethodGet, "?diagnostic=unknown"},
		{"unmatchedMethod", http.MethodPost, ""},
		{"unmatchedPath", http.MethodGet, "/unexpected"},
	} {
		req, err := http.NewRequestWithContext(ctx, control.method, endpoint+control.suffix, nil)
		if err != nil {
			return statuses, err
		}
		res, err := client.Do(req)
		if err != nil {
			return statuses, err
		}
		res.Body.Close()
		statuses[control.name] = res.StatusCode
		if res.StatusCode < 400 || res.StatusCode > 499 {
			return statuses, fmt.Errorf("Microcks accepted an unmatched request (%s HTTP %d)", control.name, res.StatusCode)
		}
	}
	return statuses, nil
}

func replayStagingPage(ctx context.Context, protocol stagingProtocol, client *http.Client, target, runner string,
	matching requestMatch, expectedBody string, times []string,
) (stagingObservation, string, error) {
	if protocol == stagingHTTP {
		return stageReaderHTTP(ctx, client, target, runner, matching, expectedBody, times)
	}
	body, err := readMicrocksPage(ctx, client, target, matching, expectedBody)
	if err != nil {
		return stagingObservation{}, "", err
	}
	// Embed the verified body verbatim. Marshaling a json.RawMessage would
	// compact the response before the pinned runner decodes the JSON value.
	var input bytes.Buffer
	input.WriteString(`{"response":`)
	input.Write(body)
	input.WriteString(`,"validationTimes":`)
	clock, _ := json.Marshal(times)
	input.Write(clock)
	input.WriteByte('}')
	observed, err := runStagingReader(ctx, runner, input.Bytes(), times, stagingVerifyFlag)
	return observed, SHA256(body), err
}

func stageReaderHTTP(ctx context.Context, client *http.Client, target, runner string, matching requestMatch,
	expectedBody string, times []string,
) (stagingObservation, string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return stagingObservation{}, "", err
	}
	var attempts atomic.Int64
	type exchangeResult struct {
		sha string
		err error
	}
	exchange := make(chan exchangeResult, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) != 1 || r.Method != matching.Method || r.URL.EscapedPath() != matching.Path ||
			r.URL.RawQuery != matching.RawQuery || r.URL.ForceQuery || r.ContentLength != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data, err := readMicrocksPage(r.Context(), client, target, matching, expectedBody)
		if err != nil {
			exchange <- exchangeResult{err: err}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		exchange <- exchangeResult{sha: SHA256(data)}
		w.Header().Set("Content-Type", jsonMediaType)
		_, _ = w.Write(data)
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	endpoint := "http://" + listener.Addr().String() + matching.Path
	if matching.RawQuery != "" {
		endpoint += "?" + matching.RawQuery
	}
	input, _ := json.Marshal(replayClock{ValidationTimes: times})
	observed, err := runStagingReader(ctx, runner, input, times, stagingHTTPFlag, endpoint)
	if attempts.Load() != 1 {
		return stagingObservation{}, "", errors.New("reader did not make exactly one replay request")
	}
	select {
	case response := <-exchange:
		if response.err != nil {
			return stagingObservation{}, "", response.err
		}
		return observed, response.sha, err
	default:
		return stagingObservation{}, "", errors.New("reader did not receive a matching Microcks response")
	}
}

func readMicrocksPage(ctx context.Context, client *http.Client, target string, matching requestMatch, expectedBody string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, matching.Method, target, nil)
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = matching.RawQuery
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || mediaType != jsonMediaType || res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected Microcks response (HTTP %d)", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(len(expectedBody))+1))
	if err != nil || string(data) != expectedBody {
		return nil, errors.New("Microcks response differs from the sanitized HAR")
	}
	return data, nil
}

func stagingRunnerCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{}
	cmd.Dir = filepath.Dir(path)
	cmd.WaitDelay = time.Second
	return cmd
}

func runStagingReader(ctx context.Context, runner string, input []byte, times []string, args ...string) (stagingObservation, error) {
	cmd := stagingRunnerCommand(ctx, runner, args...)
	cmd.Stdin = bytes.NewReader(input)
	var response limitedOutput
	cmd.Stdout = &response
	var observed stagingObservation
	if err := cmd.Run(); err != nil {
		return observed, fmt.Errorf("consumer replay runner unavailable: %w", err)
	}
	if decodeStaging(response.buf.Bytes(), &observed) != nil || observed.Observation.Output == nil ||
		(observed.Observation.Outcome != "passed" && observed.Observation.Outcome != "failed") {
		return observed, errors.New("incomplete replay observation")
	}
	if !slices.Equal(observed.ValidationTimes, times) {
		return observed, errors.New("replayed reader clock differs from the recorded times")
	}
	return observed, nil
}
