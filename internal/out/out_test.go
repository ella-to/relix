package out

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Secrets never reach the session log or a command's log.
func TestSecretsAreMasked(t *testing.T) {
	dir := t.TempDir()
	l := New(dir, "test", 1, Options{})
	l.console = &strings.Builder{}
	l.Secret("hunter2-password")
	l.Info("the password is hunter2-password")
	if err := l.Run("echo", "", nil, func(string) bool { return true }, "echo", "hunter2-password"); err != nil {
		t.Fatal(err)
	}
	l.Done(nil)
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	if len(files) != 2 {
		t.Fatalf("logs: %v", files)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "hunter2-password") {
			t.Errorf("%s shows the secret", f)
		}
	}
	if s := l.console.(*strings.Builder).String(); strings.Contains(s, "hunter2-password") {
		t.Errorf("the console shows the secret:\n%s", s)
	}
}

// On a terminal a check's line is replaced by its result; in CI each is
// a line of its own, with no color.
func TestCheckLines(t *testing.T) {
	var live strings.Builder
	l := New("", "test", 1, Options{})
	l.console, l.live, l.color = &live, true, true
	l.Begin("looking for git")
	l.OK("git 2.47")
	if s := live.String(); !strings.Contains(s, "\r\033[K") || strings.Count(s, "\n") != 1 {
		t.Errorf("terminal: the result should replace the check's line:\n%q", s)
	}

	var ci strings.Builder
	l = New("", "test", 1, Options{CI: true})
	l.console = &ci
	l.Begin("looking for git")
	l.Call("GET /v1/apps → 200")
	l.Fail("git: not found")
	s := ci.String()
	if strings.Contains(s, "\033[") || strings.Count(s, "\n") != 3 {
		t.Errorf("CI: three plain lines expected:\n%q", s)
	}
	if !l.Verbose() {
		t.Error("CI shows every command's output")
	}
}

// An error's advice is printed with its link, and Settings counts the
// rows to fix.
func TestAdviceAndSettings(t *testing.T) {
	var b strings.Builder
	l := New("", "test", 1, Options{})
	l.console = &b
	err := Fix(errors.New("no JDK"), "https://developer.android.com/studio", "install Android Studio")
	l.Fail("%v", err)
	l.Explain(fmt.Errorf("android: %w", err))
	n := l.Settings([]Setting{
		{Key: "a", Value: "x"},
		{Key: "b", Missing: true, Link: "https://example.com/b"},
		{Key: "c", Value: "bad", Problem: "must be 10 characters"},
	})
	s := b.String()
	for _, want := range []string{"install Android Studio", "↗ https://developer.android.com/studio", "↗ https://example.com/b", "must be 10 characters"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if n != 2 {
		t.Errorf("Settings: %d to fix, want 2", n)
	}
}
