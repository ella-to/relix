package out

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Secrets never reach the session log or a command's log.
func TestSecretsAreMasked(t *testing.T) {
	dir := t.TempDir()
	l := New(dir, "test", 1, false)
	l.out = &strings.Builder{}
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
	if s := l.out.(*strings.Builder).String(); strings.Contains(s, "hunter2-password") {
		t.Errorf("the console shows the secret:\n%s", s)
	}
}
