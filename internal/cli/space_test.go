package cli

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ella.to/relix/internal/out"
)

func TestParseAge(t *testing.T) {
	for in, want := range map[string]time.Duration{"1d": 24 * time.Hour, "2w": 14 * 24 * time.Hour, "12h": 12 * time.Hour, "0": 0, "90m": 90 * time.Minute} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"soon", "-1d", "d", ""} {
		if _, err := parseAge(bad); err == nil {
			t.Errorf("parseAge(%q) took it", bad)
		}
	}
}

func TestSizeAndAgo(t *testing.T) {
	for n, want := range map[int64]string{500: "500 B", 18337792: "18 MB", 4100804608: "4.1 GB"} {
		if got := size(n); got != want {
			t.Errorf("size(%d) = %q", n, got)
		}
	}
	if ago(time.Time{}) != "never used" || ago(time.Now()) != "today" || ago(time.Now().AddDate(0, 0, -5)) != "5 days ago" {
		t.Error("ago")
	}
}

// The summary lists what went and what it freed; what failed is the
// error, after the rest.
func TestSummary(t *testing.T) {
	r, w, _ := os.Pipe()
	stdout := os.Stdout
	os.Stdout = w
	l := out.New("", "test", 1, out.Options{})
	os.Stdout = stdout
	err := (&run{l: l}).summary([]removal{
		{platform: "iOS", name: "iPad (A16)", os: "iOS 26.5", why: "never used", size: 18_000_000},
		{platform: "Android", name: "old_pixel", os: "Android 15 (API 35)", why: "3 days ago", size: 4_000_000_000},
		{platform: "Android", name: "stuck", why: "never used", size: 1, err: errors.New("avdmanager failed")},
	})
	w.Close()
	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	got := string(buf[:n])
	if !strings.Contains(got, "Freed 4.0 GB: 2 removed") || !strings.Contains(got, "old_pixel") || strings.Contains(got, "  stuck") {
		t.Errorf("summary:\n%s", got)
	}
	if err == nil || !strings.Contains(err.Error(), "1 not removed") || !strings.Contains(err.Error(), "stuck") {
		t.Errorf("err %v", err)
	}
}
