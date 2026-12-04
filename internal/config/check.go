package config

import (
	"os"
	"strings"

	"ella.to/relix/internal/out"
)

func exists(p string) bool {
	_, err := os.Stat(p)
	return p != "" && err == nil
}

// IOSSettings are the iOS settings as a table, each marked when missing.
func (c *Config) IOSSettings() []out.Setting {
	i := c.IOS
	keyVal, keyNote, keyMissing := c.Rel(c.Abs(i.API.KeyFile)), "", false
	switch {
	case i.API.Key != "":
		keyVal = "from the " + c.Sources[SlotASCKey]
	case i.API.KeyFile == "":
		keyMissing, keyNote = true, "the AuthKey_<KEY ID>.p8 App Store Connect let you download once"
	case !exists(c.Abs(i.API.KeyFile)):
		keyMissing, keyNote = true, "no such file"
	}
	proj := i.Project
	if i.Workspace != "" {
		proj = i.Workspace
	}
	groups := strings.Join(i.Groups, ", ")
	return []out.Setting{
		{Key: "ios.bundle_id", Value: i.BundleID, Missing: i.BundleID == ""},
		{Key: "ios.team_id", Value: i.TeamID, Missing: i.TeamID == "", Note: "developer.apple.com > Membership"},
		{Key: "ios.project / workspace", Value: proj, Missing: proj == "" || !exists(c.Abs(proj))},
		{Key: "ios.scheme", Value: i.Scheme, Missing: i.Scheme == ""},
		{Key: "ios.api.key_id", Value: i.API.KeyID, Missing: i.API.KeyID == ""},
		{Key: "ios.api.issuer_id", Value: i.API.IssuerID, Missing: i.API.IssuerID == ""},
		{Key: "ios.api.key_file", Value: keyVal, Missing: keyMissing, Note: keyNote},
		{Key: "ios.testflight_groups", Value: groups},
		{Key: "hooks.before_ios", Value: c.Hooks.BeforeIOS},
	}
}

// AndroidSettings are the Android settings as a table. Without upload,
// Play's service account isn't needed (building only).
func (c *Config) AndroidSettings(upload bool) []out.Setting {
	a := c.Android
	ks := c.Abs(a.Signing.Keystore)
	ksVal, ksNote, ksMissing := c.Rel(ks), "", false
	switch {
	case a.Signing.Data != nil:
		ksVal = "from the " + c.Sources[SlotKeystore]
	case !exists(ks):
		ksMissing, ksNote = true, "no such file: `relix android keystore` makes one"
	}
	rows := []out.Setting{
		{Key: "android.package", Value: a.Package, Missing: a.Package == ""},
		{Key: "android.project", Value: a.Project, Missing: !exists(c.Abs(a.Project)), Note: "the Gradle project, with gradlew"},
		{Key: "android.module", Value: a.Module},
		{Key: "android.signing.keystore", Value: ksVal, Missing: ksMissing, Note: ksNote},
		{Key: "android.signing.alias", Value: a.Signing.Alias, Missing: a.Signing.Alias == ""},
		{Key: "android.signing.password", Value: a.Signing.Password, Secret: true, Missing: a.Signing.Password == "", Note: from(c.Sources[SlotKeystorePassword])},
		{Key: "hooks.before_android", Value: c.Hooks.BeforeAndroid},
	}
	if upload {
		sa, saNote, saMissing := c.Rel(c.Abs(a.Play.ServiceAccount)), "", false
		switch {
		case a.Play.Account != "":
			sa = "from the " + c.Sources[SlotServiceAccount]
		case !exists(c.Abs(a.Play.ServiceAccount)):
			saMissing, saNote = true, "no such file (README: Google Play, the service account)"
		}
		rows = append(rows,
			out.Setting{Key: "android.play.service_account", Value: sa, Missing: saMissing, Note: saNote},
			out.Setting{Key: "android.track", Value: a.Track, Note: "internal, alpha, beta or production"},
			out.Setting{Key: "android.release_status", Value: a.ReleaseStatus},
		)
	}
	return rows
}

func from(source string) string {
	if source == "" {
		return ""
	}
	return "from the " + source
}
