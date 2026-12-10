package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"ella.to/relix/internal/config"
	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/xcode"
)

func initCommand() *cli.Command {
	return &cli.Command{
		Name:  "init",
		Usage: "make .relix/config.toml for this project: finds what it can, asks the rest",
		Description: `Run it at the top of the app's repository. It looks for the Xcode project
and its scheme, bundle ID and team; the Gradle project and its applicationId;
App Store Connect keys (AuthKey_*.p8), upload keys and Play service accounts;
and imports a .release/ios/release.env and .release/android/release.env
(the hokm.online layout) when there are any. Then it asks for what it
couldn't find, with its guess as the default. Nothing is sent anywhere.`,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "take every suggestion; ask nothing"},
			&cli.BoolFlag{Name: "force", Usage: "replace an existing .relix/config.toml"},
		},
		Action: runInit,
	}
}

// prompter asks on the terminal, or takes every default with yes.
type prompter struct {
	yes bool
	in  *bufio.Reader
}

func (p *prompter) ask(question, def string) string {
	if p.yes {
		return def
	}
	if def != "" {
		fmt.Fprintf(os.Stderr, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(os.Stderr, "%s: ", question)
	}
	line, _ := p.in.ReadString('\n')
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	return def
}

// secret asks without echoing; an existing value is kept on Enter.
func (p *prompter) secret(question, def string) string {
	if p.yes {
		return def
	}
	hint := ""
	if def != "" {
		hint = " [keep the current one]"
	}
	fmt.Fprintf(os.Stderr, "%s%s: ", question, hint)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, _ := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
		return def
	}
	return p.ask("", def)
}

func (p *prompter) yesNo(question string, def bool) bool {
	d := "n"
	if def {
		d = "y"
	}
	a := strings.ToLower(p.ask(question+" (y/n)", d))
	return strings.HasPrefix(a, "y")
}

func runInit(ctx context.Context, cmd *cli.Command) error {
	root := projectRoot()
	c := config.Default()
	c.Root = root
	c.Path = filepath.Join(root, config.Dir, config.File)
	if _, err := os.Stat(c.Path); err == nil && !cmd.Bool("force") {
		return fmt.Errorf("%s exists: edit it, or run `relix init --force` to start over", c.Rel(c.Path))
	}
	p := &prompter{yes: cmd.Bool("yes"), in: stdin}
	fmt.Fprintf(os.Stderr, "Setting up Relix in %s\n\n", root)

	found := detect(root)
	for _, n := range found.notes {
		fmt.Fprintln(os.Stderr, "  found: "+n)
	}
	fmt.Fprintln(os.Stderr)

	c.App.Name = p.ask("App name", found.name)

	fmt.Fprintln(os.Stderr, "\n── iOS (App Store Connect) ──")
	c.IOS.Enabled = p.yesNo("Release on the App Store?", found.iosProject != "")
	if c.IOS.Enabled {
		proj := p.ask("Xcode project or workspace (.xcodeproj / .xcworkspace)", found.iosProject)
		if strings.HasSuffix(proj, ".xcworkspace") {
			c.IOS.Workspace = proj
		} else {
			c.IOS.Project = proj
		}
		c.IOS.Scheme = p.ask("Scheme", found.scheme)
		c.IOS.BundleID = p.ask("Bundle ID", found.bundleID)
		c.IOS.TeamID = p.ask("Team ID (developer.apple.com > Membership)", found.teamID)
		c.IOS.API.KeyID = p.ask("App Store Connect API key ID", found.ascKeyID)
		c.IOS.API.IssuerID = p.ask("App Store Connect issuer ID", found.ascIssuer)
		keyDef := found.ascKeyFile
		if keyDef == "" && c.IOS.API.KeyID != "" {
			keyDef = config.Dir + "/AuthKey_" + c.IOS.API.KeyID + ".p8"
		}
		c.IOS.API.KeyFile = p.ask("Its .p8 key file", keyDef)
		c.IOS.Groups = splitList(p.ask("TestFlight groups, comma-separated (empty: none)", strings.Join(found.groups, ", ")))
		c.IOS.VersionFile = p.ask("A version .xcconfig to keep up to date (empty: none)", found.xcconfig)
		c.IOS.Screenshots = p.ask("Screenshots folder (iphone-6.9/, iphone-6.3/, ipad-13/ in it)", or(found.iosShots, c.IOS.Screenshots))
		c.Hooks.BeforeIOS = p.ask("Command to run before the iOS build (empty: none)", found.hookIOS)
	}

	fmt.Fprintln(os.Stderr, "\n── Android (Google Play) ──")
	c.Android.Enabled = p.yesNo("Release on Google Play?", found.gradle != "")
	if c.Android.Enabled {
		c.Android.Project = p.ask("Gradle project (the folder with gradlew)", or(found.gradle, c.Android.Project))
		c.Android.Module = p.ask("App module", or(found.module, c.Android.Module))
		c.Android.Package = p.ask("Package name (applicationId)", or(found.pkg, c.IOS.BundleID))
		c.Android.Signing.Keystore = p.ask("Upload key (keystore; `relix keystore android` makes one)", or(found.keystore, c.Android.Signing.Keystore))
		c.Android.Signing.Alias = p.ask("Its alias", or(found.alias, c.Android.Signing.Alias))
		if fileExists(c.Abs(c.Android.Signing.Keystore)) {
			c.Android.Signing.Password = p.secret("Its password", found.ksPass)
		}
		c.Android.Signing.KeyPassword = found.keyPass
		c.Android.Play.ServiceAccount = p.ask("Play service account JSON key", or(found.serviceAccount, c.Android.Play.ServiceAccount))
		c.Android.Track = p.ask("Track to release to (internal, alpha, beta, production)", or(found.track, c.Android.Track))
		c.Android.ReleaseStatus = or(found.status, c.Android.ReleaseStatus)
		c.Android.ReleaseNotes = found.notes2
		c.Android.VersionFile = p.ask("A version .properties file to keep up to date (empty: none)", found.properties)
		c.Android.Listing = p.ask("Store listing folder", or(found.listing, c.Android.Listing))
		c.Android.ContactEmail = p.ask("Public support email for the listing (empty: leave Play's)", found.contact)
		c.Android.ContactWebsite = p.ask("Website for the listing (empty: leave Play's)", "")
		c.Hooks.BeforeAndroid = p.ask("Command to run before the Android build (empty: none)", found.hookAndroid)
	}

	if err := c.Write(); err != nil {
		return err
	}
	os.Chmod(filepath.Join(root, config.Dir), 0o700)
	ignored, err := ignore(root)
	if err != nil {
		return err
	}
	made := scaffold(c)

	fmt.Fprintf(os.Stderr, "\nWrote %s.\n", c.Rel(c.Path))
	if ignored {
		fmt.Fprintln(os.Stderr, "Added .relix/ to .gitignore: it holds passwords and keys.")
	}
	for _, m := range made {
		fmt.Fprintln(os.Stderr, "Made "+m)
	}
	fmt.Fprintln(os.Stderr, `
Next:
  relix vault init         encrypts every secret above into .relix/vault (ML-KEM-1024, ML-DSA-87)
  relix doctor             checks every setting and signs in to both stores
  relix keystore android   makes the upload key, if there is none yet
  relix run ios            builds it and runs it on a simulator (or: android, an emulator)
  relix release ios        build → upload → TestFlight (--listing --submit for review)
  relix release android    build → upload → track → review (--listing for the store listing)

Back up the keys and the vault's passphrase in your password manager: nothing
in .relix/ can be got again from git.`)
	return nil
}

// found is what detect learned about the project.
type found struct {
	notes []string

	name                                             string
	iosProject, scheme, bundleID, teamID             string
	ascKeyID, ascIssuer, ascKeyFile                  string
	groups                                           []string
	xcconfig, iosShots, hookIOS                      string
	gradle, module, pkg                              string
	keystore, alias, ksPass, keyPass, serviceAccount string
	track, status, notes2, properties, listing       string
	contact, hookAndroid                             string
}

// detect looks around the project for everything init can suggest.
func detect(root string) found {
	f := found{name: filepath.Base(root)}
	note := func(format string, a ...any) { f.notes = append(f.notes, fmt.Sprintf(format, a...)) }
	rel := func(p string) string {
		if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
		return p
	}

	// The hokm.online layout: settings in .release/<platform>/release.env.
	iosEnv := readEnv(filepath.Join(root, ".release", "ios", "release.env"))
	andEnv := readEnv(filepath.Join(root, ".release", "android", "release.env"))
	if len(iosEnv)+len(andEnv) > 0 {
		note("settings to import in .release/ios and .release/android")
	}

	var projects, workspaces, gradlews, xcconfigs, properties []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		depth := strings.Count(rel(p), string(filepath.Separator))
		name := d.Name()
		if d.IsDir() {
			switch {
			case p != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "build" || name == "DerivedData" || name == "Pods" || name == "dist" || name == "vendor"):
				return filepath.SkipDir
			case strings.HasSuffix(name, ".xcodeproj"):
				projects = append(projects, p)
				return filepath.SkipDir
			case strings.HasSuffix(name, ".xcworkspace"):
				workspaces = append(workspaces, p)
				return filepath.SkipDir
			case depth > 6:
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case name == "gradlew":
			gradlews = append(gradlews, filepath.Dir(p))
		case strings.HasSuffix(name, ".xcconfig") && strings.Contains(strings.ToLower(name), "version"):
			xcconfigs = append(xcconfigs, p)
		case name == "version.properties":
			properties = append(properties, p)
		}
		return nil
	})

	switch {
	case len(workspaces) > 0:
		f.iosProject = rel(workspaces[0])
	case len(projects) > 0:
		f.iosProject = rel(projects[0])
	}
	if len(projects) > 0 {
		pr := projects[0]
		note("Xcode project %s", rel(pr))
		f.bundleID = xcode.ProjectSetting(pr, "PRODUCT_BUNDLE_IDENTIFIER")
		f.teamID = xcode.ProjectSetting(pr, "DEVELOPMENT_TEAM")
		f.scheme = schemeOf(pr)
		f.name = strings.TrimSuffix(filepath.Base(pr), ".xcodeproj")
	}
	if len(xcconfigs) > 0 {
		f.xcconfig = rel(xcconfigs[0])
	}
	if len(gradlews) > 0 {
		g := gradlews[0]
		f.gradle = rel(g)
		f.module = "app"
		f.pkg = gradle.GradleSetting(filepath.Join(g, "app"), "applicationId")
		note("Gradle project %s (package %s)", rel(g), or(f.pkg, "?"))
	}
	if len(properties) > 0 {
		f.properties = rel(properties[0])
	}

	// Store assets: hokm.online kept them in distribution/.
	if dirExists(filepath.Join(root, "distribution", "app-store", "iphone-6.9")) {
		f.iosShots = "distribution/app-store"
	}
	if dirExists(filepath.Join(root, "distribution", "google-play", "listing")) {
		f.listing = "distribution/google-play"
	}

	// Keys: .relix, .release, and where Apple's own tools look.
	home, _ := os.UserHomeDir()
	for _, dir := range []string{filepath.Join(root, config.Dir), filepath.Join(root, ".release", "ios"), filepath.Join(home, ".appstoreconnect", "private_keys"), filepath.Join(home, "private_keys")} {
		if m, _ := filepath.Glob(filepath.Join(dir, "AuthKey_*.p8")); len(m) > 0 {
			f.ascKeyFile = rel(m[0])
			f.ascKeyID = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(m[0]), "AuthKey_"), ".p8")
			note("App Store Connect key %s", rel(m[0]))
			break
		}
	}
	for _, p := range []string{filepath.Join(root, config.Dir, "upload.jks"), filepath.Join(root, ".release", "android", "upload.jks")} {
		if fileExists(p) {
			f.keystore = rel(p)
			note("upload key %s", rel(p))
			break
		}
	}
	for _, p := range []string{filepath.Join(root, config.Dir, "play-service-account.json"), filepath.Join(root, ".release", "android", "play-service-account.json")} {
		if fileExists(p) {
			f.serviceAccount = rel(p)
			note("Play service account %s", rel(p))
			break
		}
	}

	// Imported settings win over guesses.
	set := func(dst *string, m map[string]string, key string) {
		if v := m[key]; v != "" {
			*dst = v
		}
	}
	set(&f.ascKeyID, iosEnv, "ASC_KEY_ID")
	set(&f.ascIssuer, iosEnv, "ASC_ISSUER_ID")
	set(&f.ascKeyFile, iosEnv, "ASC_KEY_PATH")
	set(&f.teamID, iosEnv, "APPLE_TEAM_ID")
	set(&f.bundleID, iosEnv, "IOS_BUNDLE_ID")
	if g := iosEnv["IOS_TESTFLIGHT_GROUPS"]; g != "" {
		f.groups = splitList(g)
	}
	set(&f.pkg, andEnv, "ANDROID_PACKAGE")
	set(&f.keystore, andEnv, "ANDROID_KEYSTORE")
	set(&f.ksPass, andEnv, "ANDROID_KEYSTORE_PASSWORD")
	set(&f.alias, andEnv, "ANDROID_KEY_ALIAS")
	set(&f.keyPass, andEnv, "ANDROID_KEY_PASSWORD")
	set(&f.serviceAccount, andEnv, "PLAY_SERVICE_ACCOUNT_JSON")
	set(&f.track, andEnv, "PLAY_TRACK")
	set(&f.status, andEnv, "PLAY_RELEASE_STATUS")
	set(&f.notes2, andEnv, "PLAY_RELEASE_NOTES")
	set(&f.contact, andEnv, "PLAY_CONTACT_EMAIL")
	return f
}

// schemeOf is the project's first scheme, as xcodebuild lists them, else
// the project's name.
func schemeOf(project string) string {
	name := strings.TrimSuffix(filepath.Base(project), ".xcodeproj")
	b, err := exec.Command("xcodebuild", "-list", "-json", "-project", project).Output()
	if err != nil {
		return name
	}
	var l struct {
		Project struct{ Schemes []string } `json:"project"`
	}
	if json.Unmarshal(b, &l) != nil || len(l.Project.Schemes) == 0 {
		return name
	}
	for _, s := range l.Project.Schemes {
		if s == name {
			return s
		}
	}
	return l.Project.Schemes[0]
}

// readEnv reads KEY=value lines; nothing when the file isn't there.
func readEnv(path string) map[string]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		m[strings.TrimSpace(k)] = v
	}
	return m
}

// projectRoot is the git repository's top, else the current folder.
func projectRoot() string {
	if b, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
		if r := strings.TrimSpace(string(b)); r != "" {
			return r
		}
	}
	wd, _ := os.Getwd()
	return wd
}

// ignore adds .relix/ to the project's .gitignore when it isn't there.
func ignore(root string) (bool, error) {
	p := filepath.Join(root, ".gitignore")
	b, _ := os.ReadFile(p)
	if regexp.MustCompile(`(?m)^/?\.relix/?\s*$`).Match(b) {
		return false, nil
	}
	s := string(b)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	s += "\n# Relix: config with passwords, keys, logs and builds (back it up elsewhere)\n.relix/\n"
	return true, os.WriteFile(p, []byte(s), 0o644)
}

// scaffold makes the store listing's text files and the screenshot
// folders when there are none, so the layout is plain to see.
func scaffold(c *config.Config) []string {
	var made []string
	if c.Android.Enabled {
		dir := filepath.Join(c.Abs(c.Android.Listing), "listing", c.Android.Language)
		if !dirExists(dir) {
			os.MkdirAll(filepath.Join(c.Abs(c.Android.Listing), "phone"), 0o755)
			os.MkdirAll(dir, 0o755)
			os.WriteFile(filepath.Join(dir, "title.txt"), []byte(truncate(c.App.Name, 30)+"\n"), 0o644)
			os.WriteFile(filepath.Join(dir, "short-description.txt"), []byte("One line, at most 80 characters, on what "+c.App.Name+" is.\n"), 0o644)
			os.WriteFile(filepath.Join(dir, "full-description.txt"), []byte("Up to 4,000 characters about "+c.App.Name+".\n"), 0o644)
			made = append(made, c.Rel(c.Abs(c.Android.Listing))+"/: listing texts to fill in; add icon-512.png, feature-graphic.png and phone/*.png")
		}
	}
	if c.IOS.Enabled {
		dir := filepath.Join(c.Abs(c.IOS.Screenshots), "iphone-6.9")
		if !dirExists(dir) {
			os.MkdirAll(dir, 0o755)
			made = append(made, c.Rel(dir)+"/: put the 6.9\" iPhone screenshots here (1320×2868)")
		}
	}
	return made
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
