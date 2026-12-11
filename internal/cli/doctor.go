package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/appstore"
	"ella.to/relix/internal/config"
	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/out"
	"ella.to/relix/internal/play"
	"ella.to/relix/internal/sim"
	"ella.to/relix/internal/vault"
	"ella.to/relix/internal/xcode"
)

func doctorCommand() *cli.Command {
	return &cli.Command{
		Name:      "doctor",
		ArgsUsage: "[ios|android]",
		Usage:     "check the tools, the config, the secrets and both stores; changes nothing",
		Description: `Every check is shown as it runs, and every problem with what to do and
the page to do it on. Works before ` + "`relix init`" + ` too: it then checks the tools.`,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "offline", Usage: "skip signing in to the stores"},
		},
		Action: runDoctor,
	}
}

// doctor is one doctor run: its checks, and the problems they found.
type doctor struct {
	*run
	problems []string
	warnings int
	// the platforms checked: those the config enables, or the one asked
	ios, android bool
}

// check runs one check, shown before it runs and replaced by its result.
func (d *doctor) check(what string, fn func() (string, error)) bool {
	d.l.Begin("%s", what)
	ok, err := fn()
	if err != nil {
		d.fail(what, err)
		return false
	}
	d.l.OK("%s", ok)
	return true
}

func (d *doctor) fail(what string, err error) {
	d.l.Fail("%s: %v", what, err)
	d.l.Explain(err)
	d.problems = append(d.problems, truncate(fmt.Sprintf("%s: %v", what, err), 110))
}

func (d *doctor) warn(format string, a ...any) {
	d.warnings++
	d.l.Warn(format, a...)
}

// settings prints a settings table and counts its bad rows as problems.
func (d *doctor) settings(rows []out.Setting) bool {
	d.l.Settings(rows)
	ok := true
	for _, s := range rows {
		if s.Bad() {
			why := s.Problem
			if why == "" {
				why = "missing"
			}
			d.problems = append(d.problems, s.Key+": "+why)
			ok = false
		}
	}
	return ok
}

func runDoctor(ctx context.Context, cmd *cli.Command) (err error) {
	only, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	want := func(p string) bool { return len(only) == 2 || only[0] == p }
	cfg, cfgErr := config.Load(cmd.String("config"))
	ios, android, logs := want(sim.IOS), want(sim.Android), ""
	steps := 2
	if cfgErr == nil {
		ios, android, logs = cfg.IOS.Enabled && want(sim.IOS), cfg.Android.Enabled && want(sim.Android), cfg.LogDir()
		steps = 4
		if !cmd.Bool("offline") {
			steps += btoi(ios) + btoi(android)
		}
	}
	d := &doctor{run: newRun(cmd, cfg, out.New(logs, "doctor", steps, logOptions(cmd)))}
	d.ios, d.android = ios, android
	defer func() { err = d.l.Done(err) }()
	if cfg != nil {
		d.l.Title("relix doctor: %s (%s)", cfg.App.Name, cfg.Rel(cfg.Path))
	} else {
		d.l.Title("relix doctor")
	}

	d.tools(ios, android)
	if !d.configFile(cfgErr) {
		return d.result()
	}
	d.secrets()
	iosOK, androidOK := d.settingsStep()
	if cmd.Bool("offline") {
		d.l.Skip("--offline: not signing in to the stores")
		return d.result()
	}
	if ios {
		d.appStore(ctx, iosOK)
	}
	if android {
		d.googlePlay(ctx, androidOK)
	}
	return d.result()
}

// result lists what to fix, the run's error when anything is.
func (d *doctor) result() error {
	if len(d.problems) == 0 {
		if d.warnings > 0 {
			d.l.Info("all checks passed, %d warning(s) above", d.warnings)
		}
		return nil
	}
	d.l.Title("To fix")
	for i, p := range d.problems {
		d.l.Fail("%d. %s", i+1, p)
	}
	return fmt.Errorf("%d problem(s), each explained above", len(d.problems))
}

// tools: every program the enabled platforms need.
func (d *doctor) tools(ios, android bool) {
	d.l.Step("Tools")
	d.check("git", func() (string, error) {
		o, err := exec.Command("git", "--version").Output()
		if err != nil {
			return "", out.Fix(errors.New("not installed"), config.URLGit, "install git (on macOS: xcode-select --install)")
		}
		return strings.TrimSpace(string(o)), nil
	})
	if ios {
		d.check("Xcode", func() (string, error) { return xcode.Check(d.l) })
		d.simulators(sim.IOS)
	}
	if !android {
		return
	}
	defer d.simulators(sim.Android)
	d.check("JDK "+strconv.Itoa(gradle.MinJava)+" or later", func() (string, error) {
		java, from := gradle.JavaHome()
		if java == "" {
			return "", out.Fix(errors.New("none found"), config.URLAndroidStudio, "install Android Studio (it brings one), or set JAVA_HOME")
		}
		major, line, err := gradle.JavaVersion(java)
		if err != nil {
			return "", err
		}
		if major < gradle.MinJava {
			return "", out.Fix(fmt.Errorf("%s is Java %d, from %s", java, major, from), config.URLAndroidStudio,
				fmt.Sprintf("the Android Gradle plugin needs Java %d or later: install Android Studio, or point JAVA_HOME at a newer JDK", gradle.MinJava))
		}
		d.l.Debug("%s: %s", java, line)
		return fmt.Sprintf("Java %d (%s)", major, from), nil
	})
	d.check("Android SDK", func() (string, error) {
		sdk := gradle.SDK()
		if sdk == "" {
			return "", out.Fix(errors.New("none found"), config.URLAndroidStudio, "install Android Studio and open it once, or set ANDROID_HOME")
		}
		return sdk, nil
	})
}

// simulators: devices relix run can use. Only it needs them: a missing
// tool or OS version is a warning, with how to install it.
func (d *doctor) simulators(p string) {
	what := platformTitle[p] + " (relix run)"
	d.l.Begin("%s", what)
	inv := take(p)
	if inv.err == nil && len(inv.runtimes) == 0 {
		_, inv.err = sim.PickRuntime(nil, p, "")
	}
	if inv.err != nil {
		d.warn("%s: %v", what, inv.err)
		d.l.Explain(inv.err)
		return
	}
	running := 0
	for _, dev := range inv.devices {
		if dev.Running {
			running++
		}
	}
	d.l.OK("%s: %s; %d devices, %d running", platformTitle[p], inv.runtimes[0].Name, len(inv.devices), running)
}

// configFile: the config loads, isn't readable by others, and isn't
// committed. False when there is none to go on with.
func (d *doctor) configFile(loadErr error) bool {
	d.l.Step("Config")
	if loadErr != nil {
		if !errors.Is(loadErr, config.ErrNoConfig) {
			loadErr = out.Fix(loadErr, "", "fix the line it names: config.toml.example in Relix's repository has every setting, explained")
		}
		d.fail("the config", loadErr)
		return false
	}
	c := d.cfg
	d.l.OK("%s read; no unknown settings", c.Rel(c.Path))
	if fi, err := os.Stat(c.Path); err == nil && fi.Mode().Perm()&0o077 != 0 {
		d.warn("%s can be read by others (mode %v): chmod 600 %s", c.Rel(c.Path), fi.Mode().Perm(), c.Rel(c.Path))
	}
	d.l.Begin("is %s/ git-ignored", config.Dir)
	switch err := exec.Command("git", "-C", c.Root, "check-ignore", "-q", c.Path).Run(); {
	case err == nil:
		d.l.OK("%s/ is git-ignored", config.Dir)
	case isExit(err, 1):
		d.fail(config.Dir+"/ is not git-ignored", out.Fix(errors.New("its keys, logs and builds could be committed"), "", "add the line `.relix/` to .gitignore (`relix init` does)"))
	default:
		d.l.Skip("not a git repository")
	}
	return true
}

// secrets: the vault's signature, without its passphrase, then the vault
// unlocked; secrets still in the clear.
func (d *doctor) secrets() {
	d.l.Step("Secrets")
	c := d.cfg
	plain := c.Plaintext()
	if !fileExists(c.VaultPath()) {
		d.l.Skip("no vault")
		if len(plain) > 0 {
			d.warn("%d secret(s) are in the clear: `relix vault init --remove-plaintext` encrypts them", len(plain))
		}
		return
	}
	format := ""
	ok := d.check("the vault's signature", func() (string, error) {
		raw, err := os.ReadFile(c.VaultPath())
		if err != nil {
			return "", err
		}
		if format, err = vault.FormatOf(raw); err != nil {
			return "", err
		}
		if _, err := vault.Verify(raw, c.Vault.Fingerprint); err != nil {
			return "", out.Fix(err, "", "a vault changed outside Relix is refused: restore it from your backup")
		}
		pinned := "pinned by vault.fingerprint"
		if c.Vault.Fingerprint == "" {
			pinned = "not pinned"
		}
		return fmt.Sprintf("%s: %s (%s), signature valid, %s", c.Rel(c.VaultPath()), format, vault.Algorithms(format), pinned), nil
	})
	if !ok {
		return
	}
	if format != vault.Current {
		d.formatSaid = true
		d.warn("the vault is %s: `relix vault upgrade` moves it to %s (%s)", format, vault.Current, vault.Algorithms(vault.Current))
	}
	d.l.Begin("unlocking the vault")
	if err := d.unlock(); err != nil {
		d.fail("unlocking the vault", out.Fix(err, "", "give the passphrase with --key (stdin), --key-file, RELIX_PASSPHRASE, or at the prompt"))
		return
	}
	for slot := range plain {
		d.warn("%s is also in the clear: delete the file or field once it's backed up", slot)
	}
}

// settingsStep: the settings tables, the version, and the upload key.
// It says whether each platform's settings are good enough to sign in.
func (d *doctor) settingsStep() (ios, android bool) {
	d.l.Step("Settings")
	c := d.cfg
	d.settings(c.AppSettings())
	if d.ios {
		d.l.Info("iOS")
		ios = d.settings(c.IOSSettings())
	}
	if d.android {
		d.l.Info("Android")
		android = d.settings(c.AndroidSettings(true))
	}
	d.l.Begin("the version, from git")
	if err := d.version(); err != nil {
		d.fail("the version", out.Fix(err, "", "releases are numbered from git: commit the project first"))
	} else {
		d.l.OK("numbered from git")
	}
	if android && d.cfg.Android.Signing.Alias != "" {
		d.l.Begin("the upload key")
		_, _, done, err := d.key()
		done()
		if err != nil {
			d.fail("the upload key", out.Fix(err, config.URLUploadKey, "check android.signing.alias and its password: keytool -list -keystore <file>"))
			android = false
		}
	}
	return ios, android
}

func (d *doctor) appStore(ctx context.Context, ready bool) {
	d.l.Step("App Store Connect")
	if !ready {
		d.l.Skip("not signing in: fix the iOS settings above first")
		return
	}
	d.l.Begin("signing in, finding %s", d.cfg.IOS.BundleID)
	api, app, err := d.asc(ctx)
	if err != nil {
		d.fail("App Store Connect", err)
		return
	}
	d.check("the last build uploaded", func() (string, error) {
		last, when, err := api.LatestBuild(ctx, app.ID)
		if err != nil {
			return "", err
		}
		if n, _ := strconv.Atoi(last); last != "" && d.v.Build > 0 && d.v.Build <= n {
			return "", out.Fix(fmt.Errorf("the next build, %d, is not above the last upload, %s", d.v.Build, last), "",
				fmt.Sprintf("raise version.build_offset by %d", n-d.v.Build+1))
		}
		return fmt.Sprintf("build %s %s; the next, %d, is above it", orNone(last), when, d.v.Build), nil
	})
	shots := d.cfg.Abs(d.cfg.IOS.Screenshots)
	d.l.Begin("screenshots in %s", d.cfg.Rel(shots))
	found := false
	for _, disp := range appstore.Displays {
		s, err := appstore.ReadShots(filepath.Join(shots, disp.Dir), disp)
		if err != nil {
			d.fail("screenshots "+disp.Dir, err)
			continue
		}
		if len(s) > 0 {
			found = true
			d.l.OK("screenshots %s: %d, sizes right", disp.Dir, len(s))
		}
	}
	locale := d.cfg.IOS.Locale
	if locale == "" {
		locale = app.Str("primaryLocale")
	}
	if n, err := appstore.CheckTexts(shots, locale); err != nil {
		d.fail("store listing", err)
	} else if n > 0 {
		d.l.OK("store listing %s: %d texts, within Apple's limits", locale, n)
	}
	for _, c := range appstore.Creatives {
		if _, ok, err := appstore.ReadCreative(shots, c); err != nil {
			d.fail(c.What, err)
		} else if ok {
			d.l.OK("%s: size right", c.What)
		}
	}
	if !found {
		d.warn("no screenshots in %s/iphone-6.9: the App Store requires that set (`relix init` makes the folders)", d.cfg.Rel(shots))
	}
}

func (d *doctor) googlePlay(ctx context.Context, ready bool) {
	d.l.Step("Google Play")
	if !ready {
		d.l.Skip("not signing in: fix the Android settings above first")
		return
	}
	d.l.Begin("signing in, opening an edit to look (deleted after)")
	api, err := d.play()
	if err != nil {
		d.fail("Google Play", err)
		return
	}
	edit, err := api.OpenEdit(ctx)
	if err != nil {
		d.fail("Google Play", err)
		return
	}
	defer api.DeleteEdit(ctx, edit)
	d.l.OK("signed in as %s; app %s found", api.Email(), d.cfg.Android.Package)
	d.check("the highest versionCode uploaded", func() (string, error) {
		top, err := api.HighestVersionCode(ctx, edit)
		if err != nil {
			return "", err
		}
		if d.v.Build > 0 && int64(d.v.Build) <= top {
			return "", out.Fix(fmt.Errorf("the next versionCode, %d, is not above %d", d.v.Build, top), "",
				fmt.Sprintf("raise version.build_offset by %d", top-int64(d.v.Build)+1))
		}
		return fmt.Sprintf("%d; the next, %d, is above it", top, d.v.Build), nil
	})
	api.DescribeTrack(ctx, edit, d.cfg.Android.Track)
	dir := d.cfg.Abs(d.cfg.Android.Listing)
	d.l.Begin("the store listing in %s", d.cfg.Rel(dir))
	if _, err := play.ReadText(dir, d.cfg.Android.Language); err != nil {
		d.warn("store listing: %v", err)
	} else if sets, err := play.ReadImages(dir); err != nil {
		d.warn("store listing: %v", err)
	} else {
		d.l.OK("store listing in %s: texts and %d image sets, all within Play's limits", d.cfg.Rel(dir), len(sets))
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// isExit reports whether err is a command exiting with code.
func isExit(err error, code int) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && e.ExitCode() == code
}
