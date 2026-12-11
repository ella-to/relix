package version

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMake(t *testing.T) {
	day := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	v, err := Make(day, "1a2b3", 412, false)
	if err != nil || v.Full != "2026.12.4-1a2b3" || v.Store != "2026.12.4" || v.Build != 412 {
		t.Fatalf("%+v %v", v, err)
	}
	t.Setenv("RELIX_STORE_VERSION", "2026.12.5")
	t.Setenv("RELIX_BUILD", "500")
	if v, _ := Make(day, "1a2b3", 412, false); v.Store != "2026.12.5" || v.Full != "2026.12.5-1a2b3" || v.Build != 500 {
		t.Fatalf("overrides: %+v", v)
	}
	t.Setenv("RELIX_STORE_VERSION", "Dec 5")
	if _, err := Make(day, "x", 1, false); err == nil {
		t.Fatal("a bad store version passed")
	}
}

func TestFromGit(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
			// Late at night, far from here: the day is the commit's own.
			"GIT_COMMITTER_DATE=2026-01-05T23:30:00-11:00")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, b)
		}
	}
	if _, err := FromGit(dir, 0); err == nil {
		t.Fatal("no repository, and no error")
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(dir, "a"), []byte("1"), 0o644)
	run("add", "a")
	run("commit", "-q", "-m", "one")
	run("commit", "-q", "--allow-empty", "-m", "two")
	v, err := FromGit(dir, 100)
	if err != nil || v.Build != 102 || v.Dirty || len(v.Commit) != 5 || v.Full != "2026.1.5-"+v.Commit || v.Store != "2026.1.5" {
		t.Fatalf("%+v %v", v, err)
	}
	os.WriteFile(filepath.Join(dir, "a"), []byte("2"), 0o644)
	if v, _ := FromGit(dir, 0); !v.Dirty {
		t.Fatal("a changed file isn't dirty")
	}
	p := filepath.Join(dir, "v", "Version.xcconfig")
	v.WriteXcconfig(p)
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), "CURRENT_PROJECT_VERSION = 102") {
		t.Fatalf("%s", b)
	}
}
