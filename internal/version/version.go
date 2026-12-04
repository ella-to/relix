// Package version numbers a release from git, the same way in both
// stores:
//
//	Full   2026-12-04-1a2b3  the date and the commit: Android's versionName,
//	                         and what the app can show as its version
//	Store  2026.12.4         the same date as the App Store's numbers
//	                         (CFBundleShortVersionString takes up to three)
//	Build  412               the commit count (plus an offset): both stores'
//	                         build number (CFBundleVersion, versionCode),
//	                         which must only go up
//
// Many uploads a day are fine, each with its own build; a second App Store
// release on the same day needs another store version
// (RELIX_STORE_VERSION=2026.12.5). RELIX_BUILD overrides the build.
package version

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Version struct {
	Date   string // 2026-12-04
	Commit string // 1a2b3
	Full   string // 2026-12-04-1a2b3
	Store  string // 2026.12.4
	Build  int
	Dirty  bool // uncommitted changes: this build isn't exactly any commit
}

var storeRE = regexp.MustCompile(`^\d+(\.\d+){0,2}$`)

// FromGit numbers the release for the repository at dir, today.
func FromGit(dir string, offset int) (Version, error) {
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		b, err := cmd.Output()
		return strings.TrimSpace(string(b)), err
	}
	commit, err := git("rev-parse", "--short=5", "HEAD")
	if err != nil {
		return Version{}, fmt.Errorf("%s is not a git repository with a commit: Relix numbers builds by commits", dir)
	}
	count, err := git("rev-list", "--count", "HEAD")
	if err != nil {
		return Version{}, err
	}
	n, _ := strconv.Atoi(count)
	status, _ := git("status", "--porcelain", "--untracked-files=no")
	return Make(time.Now(), commit, n+offset, status != "")
}

// Make is the version for a day, a commit and a build, with the
// environment's overrides.
func Make(day time.Time, commit string, build int, dirty bool) (Version, error) {
	v := Version{
		Date:   day.Format("2006-01-02"),
		Commit: commit,
		Store:  fmt.Sprintf("%d.%d.%d", day.Year(), day.Month(), day.Day()),
		Build:  build,
		Dirty:  dirty,
	}
	v.Full = v.Date + "-" + v.Commit
	if s := strings.TrimSpace(os.Getenv("RELIX_STORE_VERSION")); s != "" {
		if !storeRE.MatchString(s) {
			return v, fmt.Errorf("RELIX_STORE_VERSION %q is not an App Store version like 2026.12.4", s)
		}
		v.Store = s
	}
	if s := strings.TrimSpace(os.Getenv("RELIX_BUILD")); s != "" {
		b, err := strconv.Atoi(s)
		if err != nil || b <= 0 {
			return v, fmt.Errorf("RELIX_BUILD %q is not a positive whole number", s)
		}
		v.Build = b
	}
	if v.Build <= 0 {
		return v, fmt.Errorf("build number %d: it must be positive", v.Build)
	}
	return v, nil
}

// Env is the version for hooks and Gradle: RELIX_VERSION,
// RELIX_STORE_VERSION, RELIX_BUILD.
func (v Version) Env() []string {
	return []string{"RELIX_VERSION=" + v.Full, "RELIX_STORE_VERSION=" + v.Store, "RELIX_BUILD=" + strconv.Itoa(v.Build)}
}

func (v Version) String() string {
	s := fmt.Sprintf("%s (App Store %s, build %d)", v.Full, v.Store, v.Build)
	if v.Dirty {
		s += ", with uncommitted changes"
	}
	return s
}

// WriteXcconfig writes an .xcconfig with the App Store version and build.
func (v Version) WriteXcconfig(path string) error {
	return write(path, fmt.Sprintf("// Written by relix from the date and commit; do not edit.\nMARKETING_VERSION = %s\nCURRENT_PROJECT_VERSION = %d\n", v.Store, v.Build))
}

// WriteProperties writes a .properties file with Android's versionName
// and versionCode.
func (v Version) WriteProperties(path string) error {
	return write(path, fmt.Sprintf("# Written by relix from the date and commit; do not edit.\nversionName=%s\nversionCode=%d\n", v.Full, v.Build))
}

func write(path, s string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(s), 0o644)
}
