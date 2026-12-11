package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"
)

// Write saves c to its Path, with every setting explained, readable only
// by its owner: it holds passwords.
func (c *Config) Write() error {
	b, err := c.Render()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(c.Path, b, 0o600)
}

// Render is the file c is written as.
func (c *Config) Render() ([]byte, error) {
	var b bytes.Buffer
	err := fileTmpl.Execute(&b, c)
	return b.Bytes(), err
}

var fileTmpl = template.Must(template.New("config").Funcs(template.FuncMap{
	"q": strconv.Quote,
	"list": func(v []string) string {
		q := make([]string, len(v))
		for i, s := range v {
			q[i] = strconv.Quote(s)
		}
		return "[" + strings.Join(q, ", ") + "]"
	},
}).Parse(`# Relix: everything needed to build and release {{.App.Name}}.
# Written by ` + "`relix init`" + `; edit it freely. This file holds passwords:
# .relix/ is git-ignored. Back the whole folder up in a password manager,
# since nothing in it can be got again from git.
#
# Relative paths are from the project (the folder holding .relix).
# For CI, the secrets can come from the environment instead (they win), or
# from the vault with its passphrase in RELIX_PASSPHRASE:
# RELIX_ASC_KEY, RELIX_ASC_KEY_ID, RELIX_ASC_ISSUER_ID, RELIX_KEYSTORE_BASE64,
# RELIX_KEYSTORE_PASSWORD, RELIX_KEY_PASSWORD, RELIX_PLAY_SERVICE_ACCOUNT.
# ` + "`relix doctor`" + ` checks every setting and credential.

[app]
name = {{q .App.Name}}

[version]
# Every release is versioned from git, the same in both stores:
#   version        2026.12.4-1a2b3  the commit's day and hash (Android's versionName)
#   store version  2026.12.4        the same without the hash, for the App Store
#   build          the commit count  (+ build_offset): both stores' build number
# Commit before each release, so the build number goes up.
build_offset = {{.Version.BuildOffset}}

[hooks]
# Shell commands run from the project before the native build, with
# RELIX_VERSION, RELIX_STORE_VERSION, RELIX_BUILD and RELIX_PLATFORM set.
# E.g. "make ios HOKM_ENV=production" to build a Go library first.
before_ios = {{q .Hooks.BeforeIOS}}
before_android = {{q .Hooks.BeforeAndroid}}

# ─── iOS: the App Store ──────────────────────────────────────────────────
[ios]
enabled = {{.IOS.Enabled}}
# The bundle ID: Xcode > the target > Signing & Capabilities.
#   ` + URLIdentifiers + `
bundle_id = {{q .IOS.BundleID}}
# Membership details > Team ID: ` + URLAppleAccount + `
team_id = {{q .IOS.TeamID}}
# The Xcode project (or workspace) and scheme to archive.
project = {{q .IOS.Project}}
workspace = {{q .IOS.Workspace}}
scheme = {{q .IOS.Scheme}}
configuration = {{q .IOS.Configuration}}
# TestFlight groups each build is added to; an external one sends it to
# beta review. Empty: TestFlight's own settings decide.
testflight_groups = {{list .IOS.Groups}}
# How long a release waits for Apple to process the build (0: not at all).
wait_minutes = {{.IOS.WaitMinutes}}
# Optional: an .xcconfig rewritten with MARKETING_VERSION and
# CURRENT_PROJECT_VERSION before each build. Either way the archive gets
# them as build settings, which works when Info.plist uses
# $(MARKETING_VERSION) and $(CURRENT_PROJECT_VERSION), as Xcode's do.
version_file = {{q .IOS.VersionFile}}
# A folder per display type: iphone-6.9/ (required), iphone-6.5/,
# iphone-6.3/, ipad-13/; PNGs, uploaded in name order. Beside them, the rest
# of the listing, all optional: listing/<locale>/{subtitle,promotional-text,
# description,keywords,support-url,marketing-url,privacy-url,name}.txt,
# header.png (3840x1646) and search-results.png (3:2, to 3840x2560).
screenshots = {{q .IOS.Screenshots}}
# The App Store localization it all goes to; empty: the app's primary language.
locale = {{q .IOS.Locale}}

[ios.api]
# The App Store Connect API key: Users and Access > Integrations > Team
# Keys > +, access Admin. The Issuer ID is above the list; the .p8 downloads
# only once. ` + "`relix vault init`" + ` then moves it into the vault.
#   ` + URLASCKeys + `
key_id = {{q .IOS.API.KeyID}}
issuer_id = {{q .IOS.API.IssuerID}}
key_file = {{q .IOS.API.KeyFile}}

# ─── Android: Google Play ────────────────────────────────────────────────
[android]
enabled = {{.Android.Enabled}}
# applicationId in app/build.gradle.
package = {{q .Android.Package}}
# The Gradle project (the folder with gradlew) and its app module.
project = {{q .Android.Project}}
module = {{q .Android.Module}}
# internal, alpha (closed testing), beta (open testing) or production.
#   ` + URLPlayTracks + `
track = {{q .Android.Track}}
# completed, draft, or inProgress (a staged rollout).
release_status = {{q .Android.ReleaseStatus}}
# What's new, in the listing's language. Optional.
release_notes = {{q .Android.ReleaseNotes}}
# Optional: a .properties file rewritten with versionName and versionCode.
# Either way Gradle gets -Prelix.versionName and -Prelix.versionCode.
version_file = {{q .Android.VersionFile}}
# The store listing: listing/<language>/{title,short-description,
# full-description}.txt, icon-512.png, feature-graphic.png, phone/*.png.
listing = {{q .Android.Listing}}
language = {{q .Android.Language}}
# The listing's public contact details (a support address, not a personal
# one). Empty leaves them as they are on Play.
contact_email = {{q .Android.ContactEmail}}
contact_website = {{q .Android.ContactWebsite}}

[android.signing]
# The upload key (` + "`relix keystore android`" + ` makes one). Play re-signs the
# app with its own key; this one can be reset through Play support if
# lost, which takes days.
#   ` + URLUploadKey + `
keystore = {{q .Android.Signing.Keystore}}
alias = {{q .Android.Signing.Alias}}
password = {{q .Android.Signing.Password}}
key_password = {{q .Android.Signing.KeyPassword}}

[android.play]
# A Google Cloud service account's JSON key, invited in the Play Console:
#   1. enable the API: ` + URLPublisherAPI + `
#   2. Service accounts > Create > Keys > Add key > JSON:
#      ` + URLServiceAccts + `
#   3. invite its email, with release permissions: ` + URLPlayUsers + `
service_account = {{q .Android.Play.ServiceAccount}}

[vault]
# The fingerprint of the project's vault (` + "`relix vault init`" + `): the
# secrets above, encrypted with ML-KEM-1024 and signed with ML-DSA-87. A vault
# whose keys don't match is refused. Once there is a vault, the paths above
# may name files that no longer exist, and the passwords stay empty.
fingerprint = {{q .Vault.Fingerprint}}
`))
