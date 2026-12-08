package play

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ella.to/relix/internal/out"
)

func testClient(t *testing.T, h http.Handler) (*Client, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{l: out.New("", "test", 1, out.Options{}), http: srv.Client(), tok: "token", exp: time.Now().Add(time.Hour)}, srv.URL
}

func TestPages(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /reviews", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("token") {
		case "":
			fmt.Fprint(w, `{"reviews":[{"id":1},{"id":2}],"tokenPagination":{"nextPageToken":"p2"}}`)
		case "p2":
			fmt.Fprint(w, `{"reviews":[{"id":3}],"tokenPagination":{}}`)
		}
	})
	mux.HandleFunc("POST /query", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ PageToken string }
		json.NewDecoder(r.Body).Decode(&body)
		if body.PageToken == "" {
			fmt.Fprint(w, `{"rows":[{"a":1}],"nextPageToken":"n"}`)
			return
		}
		fmt.Fprint(w, `{"rows":[{"a":2},{"a":3}]}`)
	})
	p, base := testClient(t, mux)
	ctx := context.Background()

	raw, err := p.Pages(ctx, "GET", base+"/reviews?maxResults=100", nil, "reviews", 0)
	if err != nil || !strings.Contains(string(raw), `[{"id":1},{"id":2},{"id":3}]`) || strings.Contains(string(raw), "tokenPagination") {
		t.Errorf("reviews: %s %v", raw, err)
	}
	if raw, _ := p.Pages(ctx, "GET", base+"/reviews", nil, "reviews", 2); strings.Contains(string(raw), `"id":3`) {
		t.Errorf("max 2: %s", raw)
	}
	raw, err = p.Pages(ctx, "POST", base+"/query", map[string]any{"pageSize": 1}, "rows", 0)
	if err != nil || !strings.Contains(string(raw), `[{"a":1},{"a":2},{"a":3}]`) {
		t.Errorf("query: %s %v", raw, err)
	}
}

// An image (bytes) is sent again whole after a 429; the bundle (a
// stream) is not, and fails.
func TestUploadRetries(t *testing.T) {
	var calls atomic.Int32
	var last string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last = string(b)
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{}`)
	})
	p, base := testClient(t, mux)
	ctx := context.Background()
	if err := p.do(ctx, "POST", base+"/upload", nil, bytes.NewReader([]byte("png-bytes")), 9, "image/png", nil); err != nil || calls.Load() != 2 || last != "png-bytes" {
		t.Errorf("image: %v, %d calls, last body %q", err, calls.Load(), last)
	}
	calls.Store(0)
	stream := io.MultiReader(strings.NewReader("aab-bytes"))
	if err := p.Do(ctx, "POST", base+"/upload", nil, stream, 9, nil); err == nil || calls.Load() != 1 {
		t.Errorf("bundle stream: %v after %d calls; want one call and the 429", err, calls.Load())
	}
}
