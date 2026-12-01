package replay

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

const (
	stagingScenario = "perfeng-single-page"
	stagingOrigin   = "http://perfeng.example"
	stagingRoute    = "/v1/performance-catalog"
	jsonMediaType   = "application/json"

	// The reviewed Perfeng synthetic single page from the recorder's pinned seed,
	// canonically encoded with generatedAt and validUntil removed. The importer
	// checks those two varying fields separately against the traversal.
	reviewedSinglePageSHA = "e59d2ee94fd566d9f934fb069c08952fe614935813a823b6fd094f03b7aaa86c"
)

var (
	traversalID   = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
	recordedUTC   = regexp.MustCompile("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{1,9})?Z$")
	harStartedUTC = regexp.MustCompile("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{6})?[+]00:00$")
)

type stagingSnapshot struct {
	GeneratedAt string `json:"generatedAt"`
	ValidUntil  string `json:"validUntil"`
}

type stagingTraversal struct {
	SchemaVersion   int             `json:"schemaVersion"`
	Scenario        string          `json:"scenario"`
	TraversalID     string          `json:"traversalID"`
	ProviderSHA     string          `json:"providerBuildSHA256"`
	ReaderRevision  string          `json:"readerRevision"`
	Assertion       string          `json:"assertionRevision"`
	HARSHA256       string          `json:"harSHA256"`
	Snapshot        stagingSnapshot `json:"snapshot"`
	ValidationTimes []string        `json:"validationTimes"`
	Outcome         string          `json:"outcome"`
	ObservationSHA  string          `json:"observationSHA256,omitempty"`
}

type stagingCaptureMetadata struct {
	stagingTraversal
	Observation *Observation `json:"observation,omitempty"`
}

type requestMatch struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	RawQuery string `json:"rawQuery"`
}

func (matching requestMatch) cursor() string {
	return strings.TrimPrefix(matching.RawQuery, "cursor=")
}

type stagingBundle struct {
	SchemaVersion int              `json:"schemaVersion"`
	HAR           string           `json:"sanitizedHAR"`
	Traversal     stagingTraversal `json:"traversal"`
	Matching      requestMatch     `json:"matching"`
	Image         string           `json:"microcksImage"`
}

type stagingExchange struct {
	startedAt string
	body      string
	expires   time.Time
}

func PackageStaging(args []string) error {
	f := flag.NewFlagSet("package-staging", flag.ContinueOnError)
	capture := f.String("capture", "", "sanitized capture directory")
	comparison := f.Bool("comparison", false, "package the four-traversal pagination comparison")
	out := f.String("out", "", "replay bundle path")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *capture == "" || *out == "" {
		return errors.New("package-staging requires --capture and --out")
	}
	if *comparison {
		return packageStagingComparison(*capture, *out)
	}
	source, har, err := loadStagingCapture(*capture, *out)
	if err != nil {
		return err
	}
	bundle := stagingBundle{1, har, source, stagingMatch(), microcksfixture.Image}
	if _, err := validateStagingBundle(bundle); err != nil {
		return err
	}
	return filestate.Write(*out, bundle)
}

func loadStagingCapture(capture, out string) (stagingTraversal, string, error) {
	metadataPath := filepath.Join(capture, "traversal.json")
	harPath := filepath.Join(capture, "catalog.har")
	var source stagingCaptureMetadata
	if err := distinctOutput(out, metadataPath, harPath); err != nil {
		return source.stagingTraversal, "", err
	}
	metadata, err := readInput(metadataPath, 16<<10)
	if err != nil {
		return source.stagingTraversal, "", errors.New("cannot read sanitized traversal metadata")
	}
	if decodeStaging(metadata, &source) != nil || source.ObservationSHA != "" {
		return source.stagingTraversal, "", errors.New("invalid sanitized traversal metadata")
	}
	if source.Observation != nil {
		if source.Observation.Outcome != source.Outcome || source.Observation.Output == nil {
			return source.stagingTraversal, "", errors.New("invalid live observation")
		}
		source.ObservationSHA = observationSHA(*source.Observation)
	}
	har, err := readInput(harPath, 128<<10)
	if err != nil {
		return source.stagingTraversal, "", errors.New("cannot read sanitized HAR")
	}
	return source.stagingTraversal, string(har), nil
}

func stagingMatch() requestMatch {
	return requestMatch{Method: "GET", Path: stagingRoute, RawQuery: ""}
}

func validateStagingBundle(bundle stagingBundle) (stagingExchange, error) {
	var exchange stagingExchange
	traversal := bundle.Traversal
	if bundle.SchemaVersion != 1 || bundle.Image != microcksfixture.Image || bundle.Matching != stagingMatch() {
		return exchange, errors.New("invalid staging replay bundle or matching rule")
	}
	if !validStagingTraversal(traversal, stagingScenario, "passed") {
		return exchange, errors.New("invalid staging traversal identity")
	}
	exchanges, expiry, err := validateStagingCapture(bundle.HAR, traversal, []requestMatch{bundle.Matching}, []string{reviewedSinglePageSHA})
	if err != nil {
		return exchange, err
	}
	exchange = exchanges[0]
	exchange.expires = expiry
	return exchange, nil
}

func validStagingTraversal(source stagingTraversal, scenario, outcome string) bool {
	return source.SchemaVersion == 1 && source.Scenario == scenario && source.Outcome == outcome &&
		traversalID.MatchString(source.TraversalID) && digest.MatchString(source.HARSHA256) &&
		digest.MatchString(source.ProviderSHA) && digest.MatchString(source.ReaderRevision) && source.Assertion == source.ReaderRevision &&
		(source.ObservationSHA == "" || digest.MatchString(source.ObservationSHA))
}

func validateStagingCapture(har string, source stagingTraversal, matches []requestMatch, reviewedPages []string) ([]stagingExchange, time.Time, error) {
	if SHA256([]byte(har)) != source.HARSHA256 {
		return nil, time.Time{}, errors.New("sanitized HAR digest mismatch")
	}
	window, err := validateStagingClocks(source)
	if err != nil {
		return nil, time.Time{}, err
	}
	exchanges, err := importSanitizedHAR(har, matches, window)
	if err != nil {
		return nil, time.Time{}, err
	}
	for i, exchange := range exchanges {
		if err := validateStagingPage(exchange.body, source.Snapshot, reviewedPages[i]); err != nil {
			return nil, time.Time{}, fmt.Errorf("page %d: %w", i+1, err)
		}
	}
	return exchanges, window.expires, nil
}

type stagingClockWindow struct {
	first, last, expires time.Time
	freshnessChecked     bool
}

func validateStagingClocks(source stagingTraversal) (stagingClockWindow, error) {
	generated, errGenerated := replayTime(source.Snapshot.GeneratedAt)
	expires, errExpires := replayTime(source.Snapshot.ValidUntil)
	wantClocks := 2
	if source.Outcome == "failed" {
		wantClocks = 1
	}
	if errGenerated != nil || errExpires != nil || len(source.ValidationTimes) != wantClocks {
		return stagingClockWindow{}, errors.New("invalid staging clock evidence")
	}
	first, errFirst := replayTime(source.ValidationTimes[0])
	last, errLast := replayTime(source.ValidationTimes[wantClocks-1])
	if errFirst != nil || errLast != nil || first.Before(generated) || last.Before(first) || !last.Before(expires) {
		return stagingClockWindow{}, errors.New("invalid staging clock evidence")
	}
	return stagingClockWindow{first, last, expires, wantClocks == 2}, nil
}

func validateStagingPage(bodyText string, recorded stagingSnapshot, reviewedSHA string) error {
	var body map[string]any
	if decodeStaging([]byte(bodyText), &body) != nil {
		return errors.New("invalid sanitized response JSON")
	}
	snapshot, ok := body["snapshot"].(map[string]any)
	if !ok || snapshot["generatedAt"] != recorded.GeneratedAt || snapshot["validUntil"] != recorded.ValidUntil {
		return errors.New("sanitized response and traversal snapshot times differ")
	}
	delete(snapshot, "generatedAt")
	delete(snapshot, "validUntil")
	canonical, err := json.Marshal(body)
	if err != nil || SHA256(canonical) != reviewedSHA {
		return errors.New("sanitized response differs from the reviewed synthetic page")
	}
	return nil
}

func replayTime(value string) (time.Time, error) {
	if !recordedUTC.MatchString(value) {
		return time.Time{}, errors.New("expected a UTC replay timestamp")
	}
	return time.Parse(time.RFC3339Nano, value)
}

func observationSHA(o Observation) string {
	data, _ := json.Marshal(o)
	return SHA256(data)
}

func decodeStaging(data []byte, dst any) error {
	if !jsontext.Value(data).IsValid() {
		return errors.New("expected unique JSON object fields and valid UTF-8")
	}
	return Decode(bytes.NewReader(data), dst)
}

// Rebuilding the supported recorder envelope rejects extra fields at every HAR level.
func importSanitizedHAR(data string, matches []requestMatch, window stagingClockWindow) ([]stagingExchange, error) {
	var source struct {
		Log struct {
			Entries []struct {
				StartedAt string `json:"startedDateTime"`
				Response  struct {
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"response"`
			} `json:"entries"`
		} `json:"log"`
	}
	errInvalid := errors.New("invalid sanitized traversal HAR")
	if len(matches) == 1 {
		errInvalid = errors.New("invalid sanitized single-exchange HAR")
	}
	if !jsontext.Value(data).IsValid() || json.Unmarshal([]byte(data), &source) != nil || len(source.Log.Entries) != len(matches) {
		return nil, errInvalid
	}
	exchanges := make([]stagingExchange, len(matches))
	var previous time.Time
	for i, entry := range source.Log.Entries {
		started, err := time.Parse(time.RFC3339Nano, entry.StartedAt)
		if err != nil || !harStartedUTC.MatchString(entry.StartedAt) || entry.Response.Content.Text == "" ||
			started.Before(previous) || !started.Before(window.expires) ||
			(i == 0 && started.After(window.first)) || (window.freshnessChecked && started.After(window.last)) {
			return nil, errInvalid
		}
		exchanges[i] = stagingExchange{startedAt: entry.StartedAt, body: entry.Response.Content.Text}
		previous = started
	}
	var original any
	if Decode(bytes.NewBufferString(data), &original) != nil {
		return nil, errInvalid
	}
	expected, _ := json.Marshal(recorderHAR(exchanges, matches))
	canonical, err := json.Marshal(original)
	if err != nil || !bytes.Equal(canonical, expected) {
		return nil, errInvalid
	}
	return exchanges, nil
}

func recorderHAR(exchanges []stagingExchange, matches []requestMatch) map[string]any {
	entries := make([]map[string]any, len(exchanges))
	for i, exchange := range exchanges {
		matching := matches[i]
		url := stagingOrigin + matching.Path
		query := []map[string]string{}
		if matching.RawQuery != "" {
			url += "?" + matching.RawQuery
			query = append(query, map[string]string{"name": "cursor", "value": matching.cursor()})
		}
		bodyLength := len(exchange.body)
		entries[i] = map[string]any{
			"startedDateTime": exchange.startedAt, "time": 0,
			"timings": map[string]int{"send": 0, "wait": 0, "receive": 0}, "cache": map[string]any{},
			"request": map[string]any{
				"method": matching.Method, "url": url,
				"httpVersion": "HTTP/1.1", "headers": []any{}, "cookies": []any{},
				"queryString": query, "headersSize": -1, "bodySize": 0,
			},
			"response": map[string]any{
				"status": 200, "statusText": "OK", "httpVersion": "HTTP/1.1",
				"headers": []map[string]string{{"name": "Content-Type", "value": jsonMediaType}},
				"cookies": []any{}, "redirectURL": "", "headersSize": -1, "bodySize": bodyLength,
				"content": map[string]any{"size": bodyLength, "mimeType": jsonMediaType, "text": exchange.body},
			},
		}
	}
	return map[string]any{
		"log": map[string]any{
			"version": "1.2", "creator": map[string]string{"name": "Release Verification", "version": "1"},
			"entries": entries,
		},
	}
}

func distinctOutput(out string, inputs ...string) error {
	fullOut, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	outInfo, _ := os.Stat(fullOut)
	for _, input := range inputs {
		fullInput, err := filepath.Abs(input)
		if err != nil {
			return err
		}
		inputInfo, _ := os.Stat(fullInput)
		if fullOut == fullInput || (outInfo != nil && inputInfo != nil && os.SameFile(outInfo, inputInfo)) {
			return errors.New("output path must differ from the input paths")
		}
	}
	return nil
}
