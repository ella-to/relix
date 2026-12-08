// Package retry says when an API call is worth trying again, and how long
// to wait first.
//
// A 429 (too many requests) is retried for every method: the server
// refused it before doing anything. A 5xx or a broken connection is
// retried only for methods that are safe to repeat (GET, HEAD, PUT,
// DELETE): a POST or PATCH may have been done already, and doing it twice
// could make two of something, or submit twice.
package retry

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// Attempts is how many times a call is made at most.
const Attempts = 4

// Safe reports whether method can be repeated without harm.
func Safe(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

// After says whether attempt (0 for the first) is worth another try,
// given its status (0 when err is a transport error) and the response's
// Retry-After, and how long to wait.
func After(ctx context.Context, attempt int, method string, status int, err error, retryAfter string) (time.Duration, bool) {
	if attempt+1 >= Attempts || ctx.Err() != nil {
		return 0, false
	}
	switch {
	case err != nil:
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !Safe(method) {
			return 0, false
		}
	case status == http.StatusTooManyRequests:
	case status == http.StatusInternalServerError, status == http.StatusBadGateway,
		status == http.StatusServiceUnavailable, status == http.StatusGatewayTimeout:
		if !Safe(method) {
			return 0, false
		}
	default:
		return 0, false
	}
	if s, err := strconv.Atoi(retryAfter); err == nil && s >= 0 {
		return min(time.Duration(s)*time.Second, time.Minute), true
	}
	if t, err := http.ParseTime(retryAfter); err == nil {
		return min(max(time.Until(t), 0), time.Minute), true
	}
	backoff := time.Second << attempt // 1s, 2s, 4s
	return min(backoff+rand.N(500*time.Millisecond), 30*time.Second), true
}

// Sleep waits d, or until ctx is done.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
