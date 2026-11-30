package pilot

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestProviderSequences(t *testing.T) {
	for _, variant := range []string{"baseline", "candidate"} {
		t.Run(variant, func(t *testing.T) {
			s := httptest.NewServer(Catalog(variant))
			defer s.Close()
			trace, err := Observe(t.Context(), s.URL)
			if err != nil {
				t.Fatal(err)
			}
			assertSequence(t, variant, trace)
		})
	}
}

func assertSequence(t *testing.T, variant string, trace []Exchange) {
	t.Helper()
	expected := []page{{Items: []string{"B"}}}
	if variant == "candidate" {
		expected = append([]page{{Items: []string{}, Next: "C"}}, expected...)
	}
	if len(trace) != len(expected) {
		t.Fatalf("got %d pages, want %d: %+v", len(trace), len(expected), trace)
	}
	cursor := ""
	for i, e := range trace {
		var got page
		if err := json.Unmarshal(e.Body, &got); err != nil {
			t.Fatal(err)
		}
		if e.Status != 200 || e.Cursor != cursor || !reflect.DeepEqual(got, expected[i]) {
			t.Fatalf("unexpected page %d: %+v %s", i, e, e.Body)
		}
		cursor = got.Next
	}
}
