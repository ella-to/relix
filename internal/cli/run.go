package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"ella.to/relix/internal/appstore"
	"ella.to/relix/internal/config"
	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/out"
	"ella.to/relix/internal/play"
	"ella.to/relix/internal/version"
)

// run is one command's run: the project's config, its logger and,
// once asked for, its version.
type run struct {
	cmd        *cli.Command
	cfg        *config.Config
	l          *out.Logger
	v          version.Version
	unlocked   bool // the vault was opened (unlock)
	formatSaid bool // the vault's old format was already pointed out (doctor)
}

// start loads the config and opens a logger with steps numbered steps;
// the caller closes it with l.Done.
func start(cmd *cli.Command, name string, steps int) (*run, error) {
	cfg, err := config.Load(cmd.String("config"))
	if err != nil {
		return nil, err
	}
	return newRun(cmd, cfg, out.New(cfg.LogDir(), name, steps, logOptions(cmd))), nil
}

// newRun is a run with its logger; cfg may be nil (doctor, before init).
func newRun(cmd *cli.Command, cfg *config.Config, l *out.Logger) *run {
	if cfg != nil {
		l.Secret(cfg.Android.Signing.Password)
		l.Secret(cfg.Android.Signing.KeyPassword)
	}
	return &run{cmd: cmd, cfg: cfg, l: l}
}

// logOptions: --verbose and --ci.
func logOptions(cmd *cli.Command) out.Options {
	return out.Options{Verbose: cmd.Bool("verbose"), CI: ciMode(cmd)}
}

// ciMode: --ci, or a CI runner (they set CI: true, 1, or their name).
func ciMode(cmd *cli.Command) bool {
	if cmd.Bool("ci") {
		return true
	}
	v := strings.ToLower(os.Getenv("CI"))
	return v != "" && v != "false" && v != "0"
}

// version numbers this release from git, and says so.
func (r *run) version() error {
	v, err := version.FromGit(r.cfg.Root, r.cfg.Version.BuildOffset)
	if err != nil {
		return err
	}
	r.v = v
	r.l.Info("version %s", v)
	if v.Dirty {
		r.l.Warn("uncommitted changes: this build is not exactly any commit, and its number is the last commit's")
	}
	return nil
}

// asc signs in to App Store Connect and finds the app.
func (r *run) asc(ctx context.Context) (*appstore.Client, appstore.Resource, error) {
	if err := r.unlock(); err != nil {
		return nil, appstore.Resource{}, err
	}
	i := r.cfg.IOS
	if i.API.KeyID == "" || i.API.IssuerID == "" {
		return nil, appstore.Resource{}, errors.New("ios.api.key_id and ios.api.issuer_id are needed (relix init)")
	}
	key, err := r.cfg.ASCKey()
	if err != nil {
		return nil, appstore.Resource{}, err
	}
	api, err := appstore.New(r.l, i.API.KeyID, i.API.IssuerID, key)
	if err != nil {
		return nil, appstore.Resource{}, err
	}
	app, ok, err := api.FindApp(ctx, i.BundleID)
	if err != nil {
		return api, appstore.Resource{}, err
	}
	if !ok {
		return api, appstore.Resource{}, out.Fix(fmt.Errorf("no App Store Connect app for %s yet, and Apple's API can't make one", i.BundleID), appstore.URLApps,
			"Apps > + > New App: platform iOS, name "+strconv.Quote(r.cfg.App.Name)+", bundle ID "+i.BundleID+", any SKU",
			"(`relix ios release` registers the bundle ID first if it isn't)")
	}
	r.l.OK("app %q (Apple ID %s, primary language %s)", app.Str("name"), app.ID, app.Str("primaryLocale"))
	return api, app, nil
}

// play signs in to Google Play as the service account.
func (r *run) play() (*play.Client, error) {
	if err := r.unlock(); err != nil {
		return nil, err
	}
	a := r.cfg.Android
	if a.Package == "" {
		return nil, errors.New("android.package is needed (relix init)")
	}
	acct, err := r.cfg.ServiceAccount()
	if err != nil {
		return nil, fmt.Errorf("the Play service account: %w", err)
	}
	return play.New(r.l, acct, a.Package)
}

// key is the upload key, its file ready (done removes a temporary one),
// with the JDK that opens it.
func (r *run) key() (gradle.Key, string, func(), error) {
	if err := r.unlock(); err != nil {
		return gradle.Key{}, "", func() {}, err
	}
	java, from := gradle.JavaHome()
	if java == "" {
		return gradle.Key{}, "", func() {}, errors.New("no JDK found: install Android Studio, or set JAVA_HOME")
	}
	r.l.Info("Java: %s (%s)", java, from)
	path, done, err := r.cfg.KeystorePath()
	if err != nil {
		return gradle.Key{}, java, done, err
	}
	s := r.cfg.Android.Signing
	k := gradle.Key{Keystore: path, Alias: s.Alias, Password: s.Password, KeyPassword: s.KeyPass()}
	fp, err := gradle.Fingerprint(r.l, java, k)
	if err != nil {
		return k, java, done, err
	}
	r.l.OK("upload key %q opens; SHA-256 %s", k.Alias, fp)
	return k, java, done, nil
}

// prepare writes the platform's version file, if it has one, and runs
// its hook, if it has one.
func (r *run) prepare(platform, versionFile, hook string) error {
	if versionFile != "" {
		p := r.cfg.Abs(versionFile)
		var err error
		if platform == "ios" {
			err = r.v.WriteXcconfig(p)
		} else {
			err = r.v.WriteProperties(p)
		}
		if err != nil {
			return err
		}
		r.l.OK("wrote %s", r.cfg.Rel(p))
	}
	if hook == "" {
		r.l.Skip("no hooks.before_%s", platform)
		return nil
	}
	env := append(r.v.Env(), "RELIX_PLATFORM="+platform)
	show := out.Matcher("error", "Error", "ERROR", "warning:")
	if err := r.l.Run("hook-"+platform, r.cfg.Root, env, show, "sh", "-c", hook); err != nil {
		return err
	}
	r.l.OK("hooks.before_%s done", platform)
	return nil
}

// work is a clean folder for this run's output under .relix/build.
func (r *run) work(name string) (string, error) {
	dir := filepath.Join(r.cfg.BuildDir(), name)
	os.RemoveAll(dir)
	return dir, os.MkdirAll(dir, 0o700)
}

// confirm asks a yes/no question on the terminal; yes skips it.
func confirm(yes bool, question string) bool {
	if yes {
		return true
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "%s: no terminal to ask on; pass -y to answer yes\n", question)
		return false
	}
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	answer, _ := stdin.ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func itoa(n int) string { return strconv.Itoa(n) }
