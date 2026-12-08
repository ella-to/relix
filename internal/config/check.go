package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"ella.to/relix/internal/out"
)

func exists(p string) bool {
	_, err := os.Stat(p)
	return p != "" && err == nil
}

var (
	reBundleID = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	reAppleID  = regexp.MustCompile(`^[A-Z0-9]{10}$`) // team IDs and key IDs
	reUUID     = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	rePackage  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
	reLanguage = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	reKeyFile  = regexp.MustCompile(`^AuthKey_([A-Z0-9]{10})\.p8$`)
)

// ReleaseStatuses are the statuses Play takes for a release.
var ReleaseStatuses = []string{"completed", "draft", "inProgress", "halted"}

// row is a setting with its help, missing when missing, wrong when
// problem isn't empty.
func row(key, value string, missing bool, problem string) out.Setting {
	s := out.Setting{Key: key, Value: value, Missing: missing, Problem: problem}
	if s.Bad() {
		h := HelpFor(key)
		if s.Problem == "" {
			s.Note = h.Text
		}
		s.Link = h.URL
	}
	return s
}

// match is problem when v is set and doesn't match re.
func match(re *regexp.Regexp, v, problem string) string {
	if v != "" && !re.MatchString(v) {
		return problem
	}
	return ""
}

// AppSettings are the settings both platforms share.
func (c *Config) AppSettings() []out.Setting {
	on := []string{}
	if c.IOS.Enabled {
		on = append(on, "iOS")
	}
	if c.Android.Enabled {
		on = append(on, "Android")
	}
	offset := ""
	if c.Version.BuildOffset < 0 {
		offset = "can't be negative"
	}
	return []out.Setting{
		row("app.name", c.App.Name, c.App.Name == "", ""),
		row("platforms", strings.Join(on, ", "), len(on) == 0, ""),
		row("version.build_offset", fmt.Sprint(c.Version.BuildOffset), false, offset),
	}
}

// IOSSettings are the iOS settings as a table, each marked when missing
// or wrong.
func (c *Config) IOSSettings() []out.Setting {
	i := c.IOS
	keyVal, keyMissing, keyProblem := c.Rel(c.Abs(i.API.KeyFile)), false, ""
	switch {
	case i.API.Key != "":
		keyVal = "from the " + c.Sources[SlotASCKey]
	case i.API.KeyFile == "":
		keyMissing = true
	case !exists(c.Abs(i.API.KeyFile)):
		keyProblem = "no such file"
	default:
		if m := reKeyFile.FindStringSubmatch(filepath.Base(i.API.KeyFile)); m != nil && i.API.KeyID != "" && m[1] != i.API.KeyID {
			keyProblem = fmt.Sprintf("this is key %s's file, but ios.api.key_id is %s", m[1], i.API.KeyID)
		}
	}

	projKey, proj := "ios.project", i.Project
	if i.Workspace != "" {
		projKey, proj = "ios.workspace", i.Workspace
	}
	projProblem := ""
	switch {
	case proj == "":
	case !exists(c.Abs(proj)):
		projProblem = "no such folder"
	case projKey == "ios.project" && !strings.HasSuffix(proj, ".xcodeproj"):
		projProblem = "should be an .xcodeproj"
	case projKey == "ios.workspace" && !strings.HasSuffix(proj, ".xcworkspace"):
		projProblem = "should be an .xcworkspace"
	}

	groups := out.Setting{Key: "ios.testflight_groups", Value: strings.Join(i.Groups, ", ")}
	return []out.Setting{
		row("ios.bundle_id", i.BundleID, i.BundleID == "", match(reBundleID, i.BundleID, "letters, digits, - and dots, like com.example.app")),
		row("ios.team_id", i.TeamID, i.TeamID == "", match(reAppleID, i.TeamID, "10 capital letters and digits")),
		row(projKey, proj, proj == "", projProblem),
		row("ios.scheme", i.Scheme, i.Scheme == "", ""),
		row("ios.api.key_id", i.API.KeyID, i.API.KeyID == "", match(reAppleID, i.API.KeyID, "10 capital letters and digits")),
		row("ios.api.issuer_id", i.API.IssuerID, i.API.IssuerID == "", match(reUUID, i.API.IssuerID, "a UUID: 8-4-4-4-12 hexadecimal digits")),
		row("ios.api.key_file", keyVal, keyMissing, keyProblem),
		groups,
		{Key: "hooks.before_ios", Value: c.Hooks.BeforeIOS},
	}
}

// AndroidSettings are the Android settings as a table. Without upload,
// Play's service account isn't needed (building only).
func (c *Config) AndroidSettings(upload bool) []out.Setting {
	a := c.Android
	ks := c.Abs(a.Signing.Keystore)
	ksVal, ksMissing := c.Rel(ks), false
	switch {
	case a.Signing.Data != nil:
		ksVal = "from the " + c.Sources[SlotKeystore]
	case !exists(ks):
		ksMissing = true
	}
	projProblem := ""
	switch {
	case !exists(c.Abs(a.Project)):
		projProblem = "no such folder"
	case !exists(filepath.Join(c.Abs(a.Project), "gradlew")):
		projProblem = "no gradlew in it: `gradle wrapper` makes one"
	case a.Module != "" && !exists(filepath.Join(c.Abs(a.Project), a.Module)):
		projProblem = fmt.Sprintf("no module %q in it (android.module)", a.Module)
	}
	pw := row("android.signing.password", a.Signing.Password, a.Signing.Password == "", "")
	pw.Secret = true
	if pw.Note == "" {
		pw.Note = from(c.Sources[SlotKeystorePassword])
	}
	rows := []out.Setting{
		row("android.package", a.Package, a.Package == "", match(rePackage, a.Package, "like com.example.app: letters, digits and _, at least one dot")),
		row("android.project", a.Project, a.Project == "", projProblem),
		row("android.signing.keystore", ksVal, ksMissing, ""),
		row("android.signing.alias", a.Signing.Alias, a.Signing.Alias == "", ""),
		pw,
		{Key: "hooks.before_android", Value: c.Hooks.BeforeAndroid},
	}
	if !upload {
		return rows
	}
	sa, saMissing, saProblem := c.Rel(c.Abs(a.Play.ServiceAccount)), false, ""
	raw := []byte(a.Play.Account)
	switch {
	case a.Play.Account != "":
		sa = "from the " + c.Sources[SlotServiceAccount]
	case !exists(c.Abs(a.Play.ServiceAccount)):
		saMissing = true
	default:
		raw, _ = os.ReadFile(c.Abs(a.Play.ServiceAccount))
	}
	if !saMissing {
		saProblem = serviceAccountProblem(raw)
	}
	statusProblem := ""
	if !slices.Contains(ReleaseStatuses, a.ReleaseStatus) {
		statusProblem = "one of " + strings.Join(ReleaseStatuses, ", ")
	}
	return append(rows,
		row("android.play.service_account", sa, saMissing, saProblem),
		row("android.track", a.Track, a.Track == "", ""),
		row("android.release_status", a.ReleaseStatus, a.ReleaseStatus == "", statusProblem),
		row("android.language", a.Language, a.Language == "", match(reLanguage, a.Language, "a language tag, like en-US")),
	)
}

// serviceAccountProblem says what is wrong with a service account key,
// without showing any of it.
func serviceAccountProblem(raw []byte) string {
	var k struct {
		Type        string `json:"type"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
	}
	switch {
	case json.Unmarshal(raw, &k) != nil:
		return "not JSON: download the key again (Keys > Add key > JSON)"
	case k.Type != "service_account":
		return fmt.Sprintf("a %q key, not a service account's: Keys > Add key > JSON on a service account", k.Type)
	case k.ClientEmail == "" || k.PrivateKey == "":
		return "no client_email or private_key in it: download the key again"
	}
	return ""
}

func from(source string) string {
	if source == "" {
		return ""
	}
	return "from the " + source
}
