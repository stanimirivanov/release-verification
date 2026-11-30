// Package pilot implements the seeded HTTP boundary for the pagination pilot.
package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

type page struct {
	Items []string `json:"items"`
	Next  string   `json:"nextCursor,omitempty"`
}

// Catalog serves the same immutable dataset for both builds. The candidate
// applies its one-record scan limit before filtering by category.
func Catalog(variant string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items", func(w http.ResponseWriter, r *http.Request) {
		seed := [...]struct{ id, category string }{{"A", "other"}, {"B", "selected"}}
		category := r.URL.Query().Get("category")
		if category == "" {
			http.Error(w, "missing category", http.StatusBadRequest)
			return
		}
		start, end := 0, len(seed)
		switch r.URL.Query().Get("cursor") {
		case "C":
			start = 1
		case "":
			if variant == "candidate" {
				end = 1
			}
		default:
			http.Error(w, "unknown cursor", 400)
			return
		}
		p := page{Items: []string{}}
		for _, item := range seed[start:end] {
			if item.category == category {
				p.Items = append(p.Items, item.id)
			}
		}
		if end < len(seed) {
			p.Next = "C"
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
	})
	return mux
}

type Exchange struct {
	URL    string          `json:"url"`
	Cursor string          `json:"cursor"`
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// Observe follows continuation cursors until the provider returns a terminal
// page. An empty collection is a valid intermediate response.
func Observe(ctx context.Context, endpoint string) ([]Exchange, error) {
	var trace []Exchange
	seen := map[string]bool{}
	cursor := ""
	for {
		if seen[cursor] {
			return nil, fmt.Errorf("repeated cursor %q", cursor)
		}
		seen[cursor] = true
		q := url.Values{"category": {"selected"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/items?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("%s: %s", req.URL, resp.Status)
		}
		var p page
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, err
		}
		if p.Items == nil {
			return nil, fmt.Errorf("%s: missing items array", req.URL)
		}
		trace = append(trace, Exchange{req.URL.String(), cursor, resp.StatusCode, body})
		cursor = p.Next
		if cursor == "" {
			return trace, nil
		}
	}
}
