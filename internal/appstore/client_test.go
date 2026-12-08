package appstore

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"ella.to/relix/internal/out"
)

func testClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	a, err := New(out.New("", "test", 1, out.Options{}), "ABC123DEF4", "issuer", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	a.base = srv.URL
	return a
}

// All follows links.next; a 503 on a GET is tried again, on a POST it
// isn't (it may have been done); a 429 is tried again on anything.
func TestPagesAndRetries(t *testing.T) {
	var flaky, posts, limited atomic.Int32
	mux := http.NewServeMux()
	var base string
	mux.HandleFunc("GET /v1/things", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("cursor") {
		case "":
			fmt.Fprintf(w, `{"data":[{"id":"1"},{"id":"2"}],"links":{"next":"%s/v1/things?cursor=b"}}`, base)
		case "b":
			fmt.Fprint(w, `{"data":[{"id":"3"}],"links":{}}`)
		}
	})
	mux.HandleFunc("GET /v1/flaky", func(w http.ResponseWriter, r *http.Request) {
		if flaky.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"ok"}]}`)
	})
	mux.HandleFunc("POST /v1/submit", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		w.WriteHeader(503)
	})
	mux.HandleFunc("POST /v1/limited", func(w http.ResponseWriter, r *http.Request) {
		if limited.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		w.WriteHeader(201)
	})
	a := testClient(t, mux)
	base = a.base
	ctx := context.Background()

	var l List
	if err := a.All(ctx, "/v1/things", nil, &l); err != nil || len(l.Data) != 3 || l.Data[2].ID != "3" {
		t.Fatalf("All: %+v %v", l.Data, err)
	}
	if err := a.Do(ctx, "GET", "/v1/flaky", nil, nil, &l); err != nil || flaky.Load() != 3 {
		t.Errorf("flaky GET: %v after %d tries", err, flaky.Load())
	}
	if err := a.Do(ctx, "POST", "/v1/submit", nil, map[string]any{}, nil); err == nil || posts.Load() != 1 {
		t.Errorf("POST answered 503 was tried %d times (err %v); want once", posts.Load(), err)
	}
	if err := a.Do(ctx, "POST", "/v1/limited", nil, map[string]any{}, nil); err != nil || limited.Load() != 2 {
		t.Errorf("429: %v after %d tries", err, limited.Load())
	}
}
