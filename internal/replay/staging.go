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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

const (
	stagingService  = "StagingCapture"
	stagingVersion  = "1.0.0"
	stagingMockPath = "/rest/" + stagingService + "/" + stagingVersion

	stagingHTTPFlag   = "--staging-replay-endpoint"
	stagingVerifyFlag = "--staging-verify"
	stagingPagesFlag  = "--staging-pages"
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

type stagingRequestEvidence struct {
	requestMatch
	ResponseSHA string `json:"responseSHA256"`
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
	var finalReport any = &report
	defer func() {
		result = errors.Join(result, filestate.Write(*out, finalReport))
	}()

	data, err := readInput(*bundlePath, 8<<20)
	if err != nil || SHA256(data) != *expectedSHA {
		return errors.New("staging replay bundle digest mismatch or bundle unreadable")
	}
	report.Stage = "bundle validation"
	var version struct{ SchemaVersion int }
	if json.Unmarshal(data, &version) == nil && version.SchemaVersion == 2 {
		comparison := stagingComparisonReport{
			Status: "incomplete", Stage: "bundle validation", BundleSHA: *expectedSHA,
		}
		finalReport = &comparison
		return runStagingComparison(ctx, data, *runner, *out, report.ReplayStartedAt, &comparison, microcksfixture.RunIsolated)
	}
	var bundle stagingBundle
	if decodeStaging(data, &bundle) != nil {
		return errors.New("invalid staging replay bundle JSON")
	}
	exchange, err := validateStagingBundle(bundle)
	if err != nil {
		return err
	}
	source := bundle.Traversal
	report = newStagingReport(source, bundle.Image, report.BundleSHA, report.ReplayStartedAt)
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
	protocol, err := detectStagingProtocol(ctx, executable, false)
	if err != nil {
		return err
	}
	report.ReplayProtocol = protocol

	report.Stage = "Microcks startup and import"
	artifacts, err := stagingArtifacts([]requestMatch{bundle.Matching}, []stagingExchange{exchange})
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
		return agreeStagingObservation(&report, observed)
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

func newStagingReport(source stagingTraversal, image, bundleSHA string, started time.Time) stagingReport {
	basis := "outcome"
	if source.ObservationSHA != "" {
		basis = "full-observation"
	}
	return stagingReport{
		Status: "incomplete", Agreement: "unavailable", AgreementBasis: basis,
		BundleSHA: bundleSHA, HARSHA256: source.HARSHA256, ProviderSHA: source.ProviderSHA,
		ReaderRevision: source.ReaderRevision, AssertionRevision: source.Assertion,
		MicrocksImage: image, TraversalID: source.TraversalID, Snapshot: &source.Snapshot,
		ReplayStartedAt: started, LiveOutcome: source.Outcome, LiveObservation: source.ObservationSHA,
		RecordedTimes: source.ValidationTimes,
	}
}

func agreeStagingObservation(report *stagingReport, observed stagingObservation) error {
	report.Observation, report.ValidationTimes = &observed.Observation, observed.ValidationTimes
	report.Stage = "observation agreement"
	if observed.Observation.Outcome != report.LiveOutcome ||
		(report.LiveObservation != "" && observationSHA(observed.Observation) != report.LiveObservation) {
		report.Agreement = "disagreed"
		return errors.New("offline observation differs from the live observation")
	}
	report.Agreement = "agreed"
	report.Stage = "Microcks cleanup"
	return nil
}

func detectStagingProtocol(ctx context.Context, runner string, multi bool) (stagingProtocol, error) {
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
	var httpSupported, verifySupported bool
	for alternative := range strings.SplitSeq(synopsis, "|") {
		options := strings.FieldsFunc(alternative, func(r rune) bool {
			return strings.ContainsRune(" \t[]", r)
		})
		if multi && !slices.Contains(options, stagingPagesFlag) {
			continue
		}
		httpSupported = httpSupported || slices.Contains(options, stagingHTTPFlag)
		verifySupported = verifySupported || slices.Contains(options, stagingVerifyFlag)
	}
	if httpSupported {
		return stagingHTTP, nil
	}
	if verifySupported {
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

func stagingArtifacts(matches []requestMatch, recorded []stagingExchange) ([]microcksfixture.Artifact, error) {
	// This minimal OpenAPI document supplies Microcks with a service and route.
	// The provider's recorded response and the real consumer own the payload.
	matching := matches[0]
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

	exchanges := slices.Clone(recorded)
	for i := range exchanges {
		exchanges[i].startedAt = fmt.Sprintf("2000-01-01T00:00:%02dZ", i)
	}
	har := recorderHAR(exchanges, matches)
	har["log"].(map[string]any)["comment"] = "microcksId: " + stagingService + ":" + stagingVersion
	examples, err := json.Marshal(har)
	if err != nil {
		return nil, err
	}

	// Generate only the fixed dispatcher from the validated matching policy.
	var dispatcher strings.Builder
	fmt.Fprintf(&dispatcher, `apiVersion: mocks.microcks.io/v1alpha1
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
          request.getContentLengthLong() > 0) return "uncaptured"
      switch (request.getQueryString()) {
`, stagingService, stagingVersion, matching.Method, matching.Path, matching.Method, stagingMockPath+matching.Path)
	for i, match := range matches {
		query := "null"
		if match.RawQuery != "" {
			query = fmt.Sprintf("%q", match.RawQuery)
		}
		fmt.Fprintf(&dispatcher, "        case %s: return %q\n", query, exchanges[i].startedAt)
	}
	dispatcher.WriteString("        default: return \"uncaptured\"\n      }\n")
	return []microcksfixture.Artifact{
		{Name: "staging.openapi.json", Data: contract, Main: true},
		{Name: "staging.har", Data: examples},
		{Name: "staging-metadata.yaml", Data: []byte(dispatcher.String())},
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
	observed, requests, err := replayStagingTraversal(ctx, protocol, client, target, runner, 1,
		[]requestMatch{matching}, []stagingExchange{{body: expectedBody}}, times)
	if len(requests) == 0 {
		return observed, "", err
	}
	return observed, requests[0].ResponseSHA, err
}

func replayStagingTraversal(ctx context.Context, protocol stagingProtocol, client *http.Client, target, runner string,
	claimedPages int, matches []requestMatch, recorded []stagingExchange, times []string,
) (stagingObservation, []stagingRequestEvidence, error) {
	if protocol == stagingHTTP {
		return stageReaderHTTP(ctx, client, target, runner, claimedPages, matches, recorded, times)
	}
	requests := make([]stagingRequestEvidence, 0, len(matches))
	for i, matching := range matches {
		body, err := readMicrocksPage(ctx, client, target, matching, recorded[i].body)
		if err != nil {
			return stagingObservation{}, nil, err
		}
		requests = append(requests, stagingRequestEvidence{matching, SHA256(body)})
	}
	// The downloaded bodies match the recorded bytes, so use that sequence
	// with the verifier that rejects a missing, out-of-order or unused exchange.
	observed, err := replayClosedStagingTraversal(ctx, runner, claimedPages, matches, recorded, times)
	if err != nil && claimedPages > 1 {
		return observed, nil, err
	}
	return observed, requests, err
}

func replayClosedStagingTraversal(ctx context.Context, runner string, claimedPages int,
	matches []requestMatch, recorded []stagingExchange, times []string,
) (stagingObservation, error) {
	var input bytes.Buffer
	input.WriteByte('{')
	if claimedPages == 1 {
		input.WriteString(`"response":`)
	} else {
		input.WriteString(`"exchanges":[`)
	}
	for i, matching := range matches {
		if claimedPages > 1 {
			if i != 0 {
				input.WriteByte(',')
			}
			fmt.Fprintf(&input, `{"cursor":%q,"response":`, matching.cursor())
		}
		// Embed the verified body verbatim. Marshaling a json.RawMessage
		// would compact it before the pinned runner decodes the JSON value.
		input.WriteString(recorded[i].body)
		if claimedPages > 1 {
			input.WriteByte('}')
		}
	}
	if claimedPages > 1 {
		input.WriteByte(']')
	}
	input.WriteString(`,"validationTimes":`)
	clock, _ := json.Marshal(times)
	input.Write(clock)
	input.WriteByte('}')
	args := stagingRunnerArgs(claimedPages, stagingVerifyFlag)
	return runStagingReader(ctx, runner, input.Bytes(), times, args...)
}

func stagingRunnerArgs(claimedPages int, args ...string) []string {
	if claimedPages > 1 {
		return append(args, stagingPagesFlag, strconv.Itoa(claimedPages))
	}
	return args
}

func stageReaderHTTP(ctx context.Context, client *http.Client, target, runner string, claimedPages int,
	matches []requestMatch, recorded []stagingExchange, times []string,
) (stagingObservation, []stagingRequestEvidence, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return stagingObservation{}, nil, err
	}

	var mu sync.Mutex
	var unexpected bool
	var responseError error
	requests := make([]stagingRequestEvidence, 0, len(matches))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		i := len(requests)
		if i >= len(matches) || !matches[i].matches(r) {
			unexpected = true
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data, err := readMicrocksPage(r.Context(), client, target, matches[i], recorded[i].body)
		if err != nil {
			responseError = err
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", jsonMediaType)
		if _, err := w.Write(data); err != nil {
			responseError = err
			return
		}
		requests = append(requests, stagingRequestEvidence{matches[i], SHA256(data)})
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	endpoint := "http://" + listener.Addr().String() + matches[0].Path
	if matches[0].RawQuery != "" {
		endpoint += "?" + matches[0].RawQuery
	}
	input, _ := json.Marshal(replayClock{ValidationTimes: times})
	args := stagingRunnerArgs(claimedPages, stagingHTTPFlag, endpoint)
	observed, err := runStagingReader(ctx, runner, input, times, args...)
	_ = server.Close()
	mu.Lock()
	defer mu.Unlock()
	if unexpected {
		return observed, nil, errors.New("reader made an unexpected replay request")
	}
	if responseError != nil {
		return observed, nil, responseError
	}
	if len(requests) != len(matches) {
		return observed, nil, errors.New("reader did not receive all matching Microcks responses")
	}
	return observed, requests, err
}

func (matching requestMatch) matches(r *http.Request) bool {
	return r.Method == matching.Method && r.URL.EscapedPath() == matching.Path &&
		r.URL.RawQuery == matching.RawQuery && !r.URL.ForceQuery && r.ContentLength == 0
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

const stagingReaderUnverifiedMessage = "staging catalog observation is unverified"

var errStagingReaderUnverified = errors.New(stagingReaderUnverifiedMessage)

func runStagingReader(ctx context.Context, runner string, input []byte, times []string, args ...string) (stagingObservation, error) {
	cmd := stagingRunnerCommand(ctx, runner, args...)
	cmd.Stdin = bytes.NewReader(input)
	var response, stderr limitedOutput
	cmd.Stdout, cmd.Stderr = &response, &stderr
	var observed stagingObservation
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 1 &&
			response.buf.Len() == 0 && stderr.buf.String() == stagingReaderUnverifiedMessage+"\n" {
			return observed, fmt.Errorf("%w: %w", errStagingReaderUnverified, err)
		}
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
