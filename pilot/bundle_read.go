package pilot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
)

// catalogBundle holds the validated manifest and its archive members. Only v2
// bundles contain the sanitized exchanges that were used to build the HARs.
type catalogBundle struct {
	sha      string
	manifest bundleManifest
	files    map[string][]byte
	captures [2]Capture
}

func readCatalogBundle(archive []byte) (*catalogBundle, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	bundle := &catalogBundle{files: make(map[string][]byte)}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch h.Name {
		case "catalog.openapi.yaml", "replay-metadata.yaml", "manifest.json", "baseline.har", "candidate.har", "baseline-source.json", "candidate-source.json":
		default:
			return nil, fmt.Errorf("unexpected archive member %q", h.Name)
		}
		if h.Typeflag != tar.TypeReg || h.Size > maxBundleMemberSize || bundle.files[h.Name] != nil {
			return nil, fmt.Errorf("invalid or duplicate archive member %q", h.Name)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		bundle.files[h.Name] = b
	}
	if !bytes.Equal(bundle.files["catalog.openapi.yaml"], contractBytes) || !bytes.Equal(bundle.files["replay-metadata.yaml"], dispatchBytes) {
		return nil, fmt.Errorf("unexpected contract or dispatcher for this runner revision")
	}
	if err := jsonv2.Unmarshal(bundle.files["manifest.json"], &bundle.manifest, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("invalid capture manifest: %w", err)
	}
	if err := bundle.validateManifest(); err != nil {
		return nil, err
	}
	bundle.sha = digest(archive)
	return bundle, nil
}

func (b *catalogBundle) validateManifest() error {
	m := b.manifest
	expectedFiles := 5
	switch m.Version {
	case 1:
	case 2:
		expectedFiles += len(catalogVariants)
	default:
		return fmt.Errorf("unsupported capture manifest version %d", m.Version)
	}
	if m.Scenario != catalogScenario || m.Contract != digest(b.files["catalog.openapi.yaml"]) {
		return fmt.Errorf("invalid capture scenario or contract digest")
	}
	if len(m.Sources) != len(catalogVariants) || len(b.files) != expectedFiles {
		return fmt.Errorf("incomplete capture provenance or unexpected archive content")
	}
	for i, source := range m.Sources {
		variant := catalogVariants[i]
		if source.Variant != variant || !validDigest(source.ProviderSHA) || source.HAR != variant+".har" || len(b.files[source.HAR]) == 0 {
			return fmt.Errorf("invalid %s capture identity or HAR assignment", variant)
		}
		if m.Version == 1 {
			if source.Origin != "live reference client / "+variant+".json" || source.HARSHA != "" || source.Capture != "" || source.CaptureSHA != "" {
				return fmt.Errorf("invalid historical %s capture source", variant)
			}
			continue
		}
		if source.Origin != "" || source.HARSHA != digest(b.files[source.HAR]) {
			return fmt.Errorf("invalid %s HAR digest or origin", variant)
		}
		data := b.files[source.Capture]
		if source.Capture != variant+"-source.json" || len(data) == 0 || source.CaptureSHA != digest(data) {
			return fmt.Errorf("invalid %s sanitized capture assignment or digest", variant)
		}
		capture := &b.captures[i]
		if err := jsonv2.Unmarshal(data, capture); err != nil || capture.Variant != variant || capture.Build != source.ProviderSHA || capture.Contract != m.Contract {
			return fmt.Errorf("invalid %s sanitized capture identity", variant)
		}
		exchanges, err := sanitizeExchanges(capture.Exchanges)
		if err != nil {
			return fmt.Errorf("invalid %s sanitized capture: %w", variant, err)
		}
		capture.Exchanges = exchanges
		canonical, err := json.Marshal(capture)
		if err != nil || !bytes.Equal(data, canonical) {
			return fmt.Errorf("invalid %s canonical source exchanges", variant)
		}
	}
	if m.Version == 2 {
		return b.verifyHARDerivation()
	}
	return nil
}

// A v2 bundle may be original or contain an allowed reduction. Both sides
// must reproduce byte-for-byte with the same field selection.
func (b *catalogBundle) verifyHARDerivation() error {
	for _, omit := range []fieldSelection{{}, {scannedCount: true}, {nextCursor: true}, {scannedCount: true, nextCursor: true}} {
		matches := true
		for i, source := range b.manifest.Sources {
			har, err := catalogHAR(b.captures[i].Exchanges, omit)
			if err != nil {
				return err
			}
			if !bytes.Equal(har, b.files[source.HAR]) {
				matches = false
				break
			}
		}
		if matches {
			return nil
		}
	}
	return fmt.Errorf("HARs do not derive from their sanitized captures with a common reduction")
}

func (b *catalogBundle) provenanceStatus() string {
	if b.manifest.Version == 1 {
		return "historical raw capture unavailable"
	}
	return "sanitized source verified"
}
