package replay

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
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
	capture := f.String("capture", "", "sanitized single-page capture directory")
	out := f.String("out", "", "replay bundle path")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *capture == "" || *out == "" {
		return errors.New("package-staging requires --capture and --out")
	}
	metadataPath := filepath.Join(*capture, "traversal.json")
	harPath := filepath.Join(*capture, "catalog.har")
	if err := distinctOutput(*out, metadataPath, harPath); err != nil {
		return err
	}
	metadata, err := readInput(metadataPath, 16<<10)
	if err != nil {
		return errors.New("cannot read sanitized traversal metadata")
	}
	var source stagingCaptureMetadata
	if decodeStaging(metadata, &source) != nil || source.ObservationSHA != "" {
		return errors.New("invalid sanitized traversal metadata")
	}
	if source.Observation != nil {
		if source.Observation.Outcome != source.Outcome || source.Observation.Output == nil {
			return errors.New("invalid live observation")
		}
		source.ObservationSHA = observationSHA(*source.Observation)
	}
	har, err := readInput(harPath, 128<<10)
	if err != nil {
		return errors.New("cannot read sanitized HAR")
	}
	bundle := stagingBundle{1, string(har), source.stagingTraversal, stagingMatch(), microcksfixture.Image}
	if _, err := validateStagingBundle(bundle); err != nil {
		return err
	}
	return filestate.Write(*out, bundle)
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
	if traversal.SchemaVersion != 1 || traversal.Scenario != stagingScenario || traversal.Outcome != "passed" ||
		!traversalID.MatchString(traversal.TraversalID) || !digest.MatchString(traversal.ProviderSHA) ||
		!digest.MatchString(traversal.ReaderRevision) || traversal.Assertion != traversal.ReaderRevision ||
		(traversal.ObservationSHA != "" && !digest.MatchString(traversal.ObservationSHA)) {
		return exchange, errors.New("invalid staging traversal identity")
	}
	if SHA256([]byte(bundle.HAR)) != traversal.HARSHA256 {
		return exchange, errors.New("sanitized HAR digest mismatch")
	}
	generated, errGenerated := replayTime(traversal.Snapshot.GeneratedAt)
	expires, errExpires := replayTime(traversal.Snapshot.ValidUntil)
	if errGenerated != nil || errExpires != nil || len(traversal.ValidationTimes) != 2 {
		return exchange, errors.New("invalid staging clock evidence")
	}
	first, errFirst := replayTime(traversal.ValidationTimes[0])
	last, errLast := replayTime(traversal.ValidationTimes[1])
	if errFirst != nil || errLast != nil || first.Before(generated) || last.Before(first) || !last.Before(expires) {
		return exchange, errors.New("invalid staging clock evidence")
	}
	exchange, err := importSanitizedHAR(bundle.HAR, bundle.Matching, first)
	if err != nil {
		return exchange, err
	}
	var body map[string]any
	if decodeStaging([]byte(exchange.body), &body) != nil {
		return exchange, errors.New("invalid sanitized response JSON")
	}
	snapshot, ok := body["snapshot"].(map[string]any)
	if !ok || snapshot["generatedAt"] != traversal.Snapshot.GeneratedAt || snapshot["validUntil"] != traversal.Snapshot.ValidUntil {
		return exchange, errors.New("sanitized response and traversal snapshot times differ")
	}
	delete(snapshot, "generatedAt")
	delete(snapshot, "validUntil")
	canonical, err := json.Marshal(body)
	if err != nil || SHA256(canonical) != reviewedSinglePageSHA {
		return exchange, errors.New("sanitized response differs from the reviewed synthetic page")
	}
	exchange.expires = expires
	return exchange, nil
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

// Read only the two variable fields from the one-exchange recorder envelope.
// Rebuilding the supported envelope rejects extra fields at every HAR level.
func importSanitizedHAR(data string, matching requestMatch, first time.Time) (stagingExchange, error) {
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
	var exchange stagingExchange
	errInvalid := errors.New("invalid sanitized single-exchange HAR")
	if !jsontext.Value(data).IsValid() || json.Unmarshal([]byte(data), &source) != nil || len(source.Log.Entries) != 1 {
		return exchange, errInvalid
	}
	entry := source.Log.Entries[0]
	exchange.startedAt, exchange.body = entry.StartedAt, entry.Response.Content.Text
	started, err := time.Parse(time.RFC3339Nano, exchange.startedAt)
	if err != nil || !harStartedUTC.MatchString(exchange.startedAt) || started.After(first) || exchange.body == "" {
		return exchange, errInvalid
	}
	var original any
	if Decode(bytes.NewBufferString(data), &original) != nil {
		return exchange, errInvalid
	}
	expected, _ := json.Marshal(recorderHAR(exchange, matching))
	canonical, err := json.Marshal(original)
	if err != nil || !bytes.Equal(canonical, expected) {
		return exchange, errInvalid
	}
	return exchange, nil
}

func recorderHAR(exchange stagingExchange, matching requestMatch) map[string]any {
	bodyLength := len(exchange.body)
	entry := map[string]any{
		"startedDateTime": exchange.startedAt, "time": 0,
		"timings": map[string]int{"send": 0, "wait": 0, "receive": 0}, "cache": map[string]any{},
		"request": map[string]any{
			"method": matching.Method, "url": stagingOrigin + matching.Path,
			"httpVersion": "HTTP/1.1", "headers": []any{}, "cookies": []any{},
			"queryString": []any{}, "headersSize": -1, "bodySize": 0,
		},
		"response": map[string]any{
			"status": 200, "statusText": "OK", "httpVersion": "HTTP/1.1",
			"headers": []map[string]string{{"name": "Content-Type", "value": jsonMediaType}},
			"cookies": []any{}, "redirectURL": "", "headersSize": -1, "bodySize": bodyLength,
			"content": map[string]any{"size": bodyLength, "mimeType": jsonMediaType, "text": exchange.body},
		},
	}
	return map[string]any{
		"log": map[string]any{
			"version": "1.2", "creator": map[string]string{"name": "Release Verification", "version": "1"},
			"entries": []map[string]any{entry},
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
