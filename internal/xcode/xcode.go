// Package xcode archives, signs and uploads an iOS app with xcodebuild.
//
// Signing is automatic, through the App Store Connect API key: Xcode
// makes or renews the distribution certificate and the App Store profile
// itself, so nothing is set up by hand in Keychain or the developer site.
// The key needs the Admin role (or App Manager with access to
// Certificates, Identifiers & Profiles).
package xcode

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"ella.to/relix/internal/out"
)

// Auth is the API key xcodebuild signs and uploads with.
type Auth struct{ KeyPath, KeyID, IssuerID string }

func (a Auth) args() []string {
	return []string{
		"-allowProvisioningUpdates",
		"-authenticationKeyPath", a.KeyPath,
		"-authenticationKeyID", a.KeyID,
		"-authenticationKeyIssuerID", a.IssuerID,
	}
}

// Options say what to archive.
type Options struct {
	Root                       string // the project, where xcodebuild runs
	Project, Workspace, Scheme string
	Configuration              string
	TeamID, BundleID           string
	StoreVersion               string // MARKETING_VERSION
	Build                      int    // CURRENT_PROJECT_VERSION
	WorkDir                    string // the archive and DerivedData go here
	Auth                       Auth
}

// Archive is a signed archive.
type Archive struct {
	Path                           string
	BundleID, Version, Build, Sign string
}

// URLXcode is where Xcode is installed from.
const URLXcode = "https://apps.apple.com/app/xcode/id497799835"

// Check finds the tools and says which Xcode they are.
func Check(l *out.Logger) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", out.Fix(errors.New("iOS apps are built on macOS only"), "", "run the iOS commands on a Mac (a macOS runner in CI), or set ios.enabled = false here")
	}
	for _, tool := range []string{"xcodebuild", "xcrun", "plutil"} {
		if _, err := exec.LookPath(tool); err != nil {
			return "", out.Fix(fmt.Errorf("%s is not installed", tool), URLXcode, "install Xcode from the App Store, open it once, then: xcode-select --install")
		}
	}
	o, err := l.Output("", nil, "xcodebuild", "-version")
	if err != nil {
		return "", out.Fix(fmt.Errorf("xcodebuild does not work: %s", strings.Join(strings.Fields(o), " ")), URLXcode,
			"point the developer tools at the full Xcode app (not the Command Line Tools):",
			"  sudo xcode-select -s /Applications/Xcode.app/Contents/Developer",
			"then accept the license once: sudo xcodebuild -license accept")
	}
	return strings.Join(strings.Fields(o), " "), nil
}

// ArchiveApp archives and signs the app, with the version given as build
// settings, and checks the archive has it.
func ArchiveApp(l *out.Logger, o Options) (Archive, error) {
	path := filepath.Join(o.WorkDir, o.Scheme+".xcarchive")
	os.RemoveAll(path)
	args := []string{"archive"}
	if o.Workspace != "" {
		args = append(args, "-workspace", o.Workspace)
	} else {
		args = append(args, "-project", o.Project)
	}
	args = append(args,
		"-scheme", o.Scheme, "-configuration", o.Configuration,
		"-destination", "generic/platform=iOS",
		"-archivePath", path,
		"-derivedDataPath", filepath.Join(o.WorkDir, "DerivedData"),
		// Build settings given here apply to every target: no
		// PRODUCT_BUNDLE_IDENTIFIER, or extensions would get the app's.
		"DEVELOPMENT_TEAM="+o.TeamID, "CODE_SIGN_STYLE=Automatic",
		"MARKETING_VERSION="+o.StoreVersion, "CURRENT_PROJECT_VERSION="+strconv.Itoa(o.Build),
	)
	args = append(args, o.Auth.args()...)
	show := out.Matcher("error:", "** ARCHIVE", "Signing Identity", "Provisioning Profile", "provisioning profile", "certificate")
	if err := l.Run("archive", o.Root, nil, show, "xcodebuild", args...); err != nil {
		l.Hint("signing errors: the API key needs the Admin role (or App Manager with Certificates, Identifiers & Profiles)")
		return Archive{}, err
	}
	info := filepath.Join(path, "Info.plist")
	read := func(k string) string {
		s, _ := l.Output(o.Root, nil, "plutil", "-extract", "ApplicationProperties."+k, "raw", "-o", "-", info)
		return strings.TrimSpace(s)
	}
	a := Archive{Path: path, BundleID: read("CFBundleIdentifier"), Version: read("CFBundleShortVersionString"), Build: read("CFBundleVersion"), Sign: read("SigningIdentity")}
	l.OK("%s: %s %s (%s), signed by %s, %s", filepath.Base(path), a.BundleID, a.Version, a.Build, a.Sign, out.MB(dirSize(path)))
	if a.BundleID != o.BundleID {
		return a, out.Fix(fmt.Errorf("the archive is %s, but ios.bundle_id is %s", a.BundleID, o.BundleID), "",
			"set the app target's bundle ID in Xcode (Signing & Capabilities), or fix ios.bundle_id")
	}
	if a.Version != o.StoreVersion || a.Build != strconv.Itoa(o.Build) {
		l.Hint("the app's Info.plist must use $(MARKETING_VERSION) for CFBundleShortVersionString and")
		l.Hint("$(CURRENT_PROJECT_VERSION) for CFBundleVersion (Xcode's default), or set ios.version_file")
		return a, fmt.Errorf("the archive is %s (%s), not %s (%d)", a.Version, a.Build, o.StoreVersion, o.Build)
	}
	return a, nil
}

// Upload sends the archive straight to App Store Connect, with symbols.
func Upload(l *out.Logger, root string, a Archive, team, workDir string, auth Auth) error {
	opts := filepath.Join(workDir, "ExportOptions.plist")
	if err := os.WriteFile(opts, []byte(exportOptions(team)), 0o644); err != nil {
		return err
	}
	l.Info("export options: App Store Connect, upload straight from the archive, with symbols")
	args := append([]string{"-exportArchive",
		"-archivePath", a.Path,
		"-exportOptionsPlist", opts,
		"-exportPath", filepath.Join(workDir, "export"),
	}, auth.args()...)
	show := out.Matcher("error:", "** EXPORT", "Upload", "upload", "Progress", "Uploaded", "Signing Identity", "Provisioning Profile")
	if err := l.Run("upload", root, nil, show, "xcodebuild", args...); err != nil {
		l.Hint("\"bundle version must be higher\": that build number was used; commit, or set RELIX_BUILD")
		return err
	}
	return nil
}

// ProjectSetting reads a build setting out of an Xcode project, for
// `relix init` to suggest (the bundle ID, the team).
func ProjectSetting(project, key string) string {
	b, _ := os.ReadFile(filepath.Join(project, "project.pbxproj"))
	for _, m := range regexp.MustCompile(key+` = "?([^";]+)"?;`).FindAllSubmatch(b, -1) {
		if v := string(m[1]); !strings.Contains(v, "$(") {
			return v
		}
	}
	return ""
}

// exportOptions uploads straight to App Store Connect from the archive.
func exportOptions(team string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>method</key><string>app-store-connect</string>
	<key>destination</key><string>upload</string>
	<key>teamID</key><string>` + team + `</string>
	<key>signingStyle</key><string>automatic</string>
	<key>uploadSymbols</key><true/>
	<key>manageAppVersionAndBuildNumber</key><false/>
</dict>
</plist>
`
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// SimOptions say what to build for a simulator.
type SimOptions struct {
	Root                       string
	Project, Workspace, Scheme string
	Configuration              string // Debug
	BundleID                   string // the app among the products
	Device                     string // the simulator's UDID
	DerivedData                string // kept between runs: builds are incremental
	Env                        []string
}

// BuildForSimulator builds the app for the simulator and returns its .app.
func BuildForSimulator(l *out.Logger, o SimOptions) (string, error) {
	args := []string{"build"}
	if o.Workspace != "" {
		args = append(args, "-workspace", o.Workspace)
	} else {
		args = append(args, "-project", o.Project)
	}
	args = append(args,
		"-scheme", o.Scheme, "-configuration", o.Configuration,
		"-destination", "id="+o.Device,
		"-derivedDataPath", o.DerivedData,
	)
	show := out.Matcher("error:", "** BUILD")
	if err := l.Run("build-simulator", o.Root, o.Env, show, "xcodebuild", args...); err != nil {
		return "", err
	}
	products := filepath.Join(o.DerivedData, "Build", "Products", o.Configuration+"-iphonesimulator")
	apps, _ := filepath.Glob(filepath.Join(products, "*.app"))
	for _, app := range apps {
		id, _ := l.Output("", nil, "plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(app, "Info.plist"))
		if strings.TrimSpace(id) == o.BundleID {
			return app, nil
		}
	}
	if len(apps) == 1 {
		return apps[0], nil
	}
	return "", out.Fix(fmt.Errorf("no app with bundle ID %s among the %d in %s", o.BundleID, len(apps), products), "",
		"check ios.bundle_id against the target's bundle ID for the "+o.Configuration+" configuration")
}

// BundleIDOf is an .app's bundle ID.
func BundleIDOf(l *out.Logger, app string) string {
	id, _ := l.Output("", nil, "plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(app, "Info.plist"))
	return strings.TrimSpace(id)
}
