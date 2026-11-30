package pilot

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSanitizedHAR(t *testing.T) {
	token := "SECRET"
	trace := []Exchange{
		{URL: "https://user:SECRET@private.example/items?category=selected&auth=SECRET", Status: 200, Body: json.RawMessage(`{"items":[],"nextCursor":"SECRET","private":"SECRET"}`)},
		{URL: "https://private.example/items?category=selected&cursor=SECRET", Cursor: token, Status: 200, Body: json.RawMessage(`{"items":["B"],"private":"SECRET"}`)},
	}
	har, err := sanitizeHAR(trace)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(har, []byte(token)) || bytes.Contains(har, []byte("private.example")) || strings.Count(string(har), "page-1") < 2 {
		t.Fatalf("bad sanitization: %s", har)
	}
	trace[1].Cursor = "different"
	if _, err := sanitizeHAR(trace); err == nil {
		t.Fatal("accepted disconnected cursor")
	}
}
