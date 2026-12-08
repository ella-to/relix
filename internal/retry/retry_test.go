package retry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAfter(t *testing.T) {
	ctx := context.Background()
	broken := errors.New("connection reset")
	cases := []struct {
		name    string
		attempt int
		method  string
		status  int
		err     error
		after   string
		retry   bool
	}{
		{"429 on a POST", 0, "POST", 429, nil, "", true},
		{"503 on a GET", 0, "GET", 503, nil, "", true},
		{"503 on a POST: may be done", 0, "POST", 503, nil, "", false},
		{"503 on a PATCH: may be done", 0, "PATCH", 503, nil, "", false},
		{"a broken GET", 1, "GET", 0, broken, "", true},
		{"a broken POST", 0, "POST", 0, broken, "", false},
		{"404", 0, "GET", 404, nil, "", false},
		{"409", 0, "GET", 409, nil, "", false},
		{"the last attempt", Attempts - 1, "GET", 503, nil, "", false},
		{"cancelled", 0, "GET", 0, context.Canceled, "", false},
	}
	for _, c := range cases {
		if _, ok := After(ctx, c.attempt, c.method, c.status, c.err, c.after); ok != c.retry {
			t.Errorf("%s: retry %v, want %v", c.name, ok, c.retry)
		}
	}
	if d, _ := After(ctx, 0, "GET", 429, nil, "7"); d != 7*time.Second {
		t.Errorf("Retry-After 7: waits %v", d)
	}
	if d, _ := After(ctx, 2, "GET", 503, nil, ""); d < 4*time.Second || d > 5*time.Second {
		t.Errorf("third attempt waits %v, want 4s and a little", d)
	}
}
