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
		json.NewEncoder(w).Encode(struct {
			page
			Scanned int `json:"scannedCount"`
		}{p, end - start})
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
	trace, err := observePages(ctx, endpoint, nil)
	if err != nil {
		return nil, err
	}
	return trace, nil
}

func observePages(ctx context.Context, endpoint string, inspect func(Exchange)) ([]Exchange, error) {
	var trace []Exchange
	err := walkPages(ctx, endpoint, inspect, func(exchange Exchange, _ page) bool {
		trace = append(trace, exchange)
		return true
	})
	return trace, err
}

// Inspect sees each successful HTTP response before decoding its body. A
// visitor returns false when its consumer has finished reading.
func walkPages(ctx context.Context, endpoint string, inspect func(Exchange), visit func(Exchange, page) bool) error {
	seen := map[string]bool{}
	cursor := ""
	for {
		if seen[cursor] {
			return fmt.Errorf("repeated cursor %q", cursor)
		}
		seen[cursor] = true
		q := url.Values{"category": {"selected"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/items?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("%s: %s", req.URL, resp.Status)
		}
		exchange := Exchange{req.URL.String(), cursor, resp.StatusCode, body}
		if inspect != nil {
			inspect(exchange)
		}
		var p page
		if err := json.Unmarshal(body, &p); err != nil {
			return err
		}
		if p.Items == nil {
			return fmt.Errorf("%s: missing items array", req.URL)
		}
		if !visit(exchange, p) {
			return nil
		}
		cursor = p.Next
		if cursor == "" {
			return nil
		}
	}
}
