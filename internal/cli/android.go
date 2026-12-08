package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/config"
	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/out"
	"ella.to/relix/internal/play"
)

func androidCommand() *cli.Command {
	return &cli.Command{
		Name:  "android",
		Usage: "build, upload, list and inspect the Android app (Google Play)",
		Commands: []*cli.Command{
			{
				Name:  "release",
				Usage: "build, sign, upload, put on the track and send for review; optionally the store listing",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "track", Usage: "internal, alpha, beta or production (default: android.track)"},
					&cli.StringFlag{Name: "status", Usage: "completed, draft or inProgress (default: android.release_status)"},
					&cli.FloatFlag{Name: "rollout", Usage: "a staged rollout to this share of users, 0.1 for 10% (status inProgress)"},
					&cli.StringFlag{Name: "notes", Usage: "what's new (default: android.release_notes)"},
					&cli.BoolFlag{Name: "listing", Usage: "send the store listing (texts, images, screenshots) with the release"},
				},
				Action: androidRelease,
			},
			{
				Name:   "build",
				Usage:  "build and sign the release bundle only (the very first upload of a new app is by hand)",
				Action: androidBuild,
			},
			{
				Name:   "keystore",
				Usage:  "make the upload key, and save its password in the config",
				Action: androidKeystore,
			},
			{
				Name:   "listing",
				Usage:  "send the store listing alone (texts, icon, feature graphic, screenshots) for review",
				Flags:  []cli.Flag{&cli.BoolFlag{Name: "dry-run", Usage: "compare with Play, and change nothing"}},
				Action: androidListing,
			},
			{
				Name:  "report",
				Usage: "releases, reviews, vitals, crashes and ANRs from the Play Console (read-only) on stdout",
				Flags: []cli.Flag{
					&cli.IntFlag{Name: "days", Value: 28, Usage: "how many days of vitals"},
					&cli.StringFlag{Name: "format", Value: "md", Usage: "md or json"},
				},
				Action: androidReport,
			},
		},
	}
}

// androidPreflight: the settings, the upload key and, to upload, Google
// Play (the app, a versionCode above every upload so far).
func (r *run) androidPreflight(ctx context.Context, upload bool) (gradle.Key, string, func(), *play.Client, error) {
	r.l.Step("Settings")
	nothing := func() {}
	if err := r.unlock(); err != nil {
		return gradle.Key{}, "", nothing, nil, err
	}
	if !r.cfg.Android.Enabled {
		return gradle.Key{}, "", nothing, nil, errors.New("android.enabled is false in " + r.cfg.Rel(r.cfg.Path))
	}
	if n := r.l.Settings(r.cfg.AndroidSettings(upload)); n > 0 {
		return gradle.Key{}, "", nothing, nil, fmt.Errorf("%d Android setting(s) missing in %s", n, r.cfg.Rel(r.cfg.Path))
	}
	if err := r.version(); err != nil {
		return gradle.Key{}, "", nothing, nil, err
	}
	if gradle.SDK() == "" {
		return gradle.Key{}, "", nothing, nil, errors.New("no Android SDK found: install Android Studio, or set ANDROID_HOME")
	}
	key, java, done, err := r.key()
	if err != nil || !upload {
		return key, java, done, nil, err
	}

	r.l.Step("Google Play")
	api, err := r.play()
	if err != nil {
		return key, java, done, nil, err
	}
	edit, err := api.OpenEdit(ctx)
	if err != nil {
		return key, java, done, api, err
	}
	defer api.DeleteEdit(ctx, edit) // only looking
	r.l.OK("signed in as %s; app %s found", api.Email(), r.cfg.Android.Package)
	top, err := api.HighestVersionCode(ctx, edit)
	if err != nil {
		return key, java, done, api, err
	}
	api.DescribeTrack(ctx, edit, r.cfg.Android.Track)
	if int64(r.v.Build) <= top {
		return key, java, done, api, fmt.Errorf("versionCode %d is not above %d, the highest uploaded: commit, or set RELIX_BUILD=%d (or raise version.build_offset)", r.v.Build, top, top+1)
	}
	r.l.OK("versionCode %d is above %d", r.v.Build, top)
	return key, java, done, api, nil
}

// bundle runs the hook, builds the signed bundle and checks its signer.
func (r *run) bundle(key gradle.Key, java string) (string, error) {
	a := r.cfg.Android
	r.l.Step("Before the build")
	if err := r.prepare("android", a.VersionFile, r.cfg.Hooks.BeforeAndroid); err != nil {
		return "", err
	}

	r.l.Step("Building and signing the bundle (Gradle bundleRelease)")
	built, err := gradle.Bundle(r.l, gradle.Options{
		Project: r.cfg.Abs(a.Project), Module: a.Module, Java: java, SDK: gradle.SDK(),
		Key: key, VersionName: r.v.Full, VersionCode: r.v.Build,
	})
	if err != nil {
		return "", err
	}
	work, err := r.work("android")
	if err != nil {
		return "", err
	}
	aab := filepath.Join(work, fmt.Sprintf("%s-%s-%d.aab", strings.ReplaceAll(strings.ToLower(r.cfg.App.Name), " ", "-"), r.v.Full, r.v.Build))
	b, err := os.ReadFile(built)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(aab, b, 0o644); err != nil {
		return "", err
	}
	signed, owner := gradle.Signer(r.l, java, aab)
	want, _ := gradle.Fingerprint(r.l, java, key)
	switch {
	case signed == "":
		return "", errors.New("the bundle is not signed; Play refuses unsigned bundles")
	case signed != want:
		return "", fmt.Errorf("the bundle is signed by %s, not the upload key %s: does build.gradle set its own signingConfig?", signed, want)
	}
	r.l.OK("%s (%s), signed with the upload key (%s)", r.cfg.Rel(aab), mbOf(len(b)), owner)
	return aab, nil
}

func androidBuild(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "android-build", 3)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Building %s for Google Play (no upload)", r.cfg.App.Name)
	key, java, done, _, err := r.androidPreflight(ctx, false)
	defer done()
	if err != nil {
		return err
	}
	aab, err := r.bundle(key, java)
	if err == nil {
		r.l.Info("a new app's first bundle is uploaded by hand: Play Console > Testing > Internal testing > Create new release > %s", r.cfg.Rel(aab))
	}
	return err
}

func androidRelease(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "android-release", 5)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	a := &r.cfg.Android
	if t := cmd.String("track"); t != "" {
		a.Track = t
	}
	if s := cmd.String("status"); s != "" {
		a.ReleaseStatus = s
	}
	if n := cmd.String("notes"); n != "" {
		a.ReleaseNotes = n
	}
	rollout := cmd.Float("rollout")
	if rollout != 0 {
		a.ReleaseStatus = "inProgress"
	}
	if a.ReleaseStatus == "inProgress" && (rollout <= 0 || rollout >= 1) {
		return out.Fix(play.ErrNoFraction, config.URLReleaseStatus, "e.g. relix android release --track production --rollout 0.2; later releases raise it, 1 is everyone (status completed)")
	}
	r.l.Title("Releasing %s to Google Play (%s track)", r.cfg.App.Name, a.Track)
	key, java, done, api, err := r.androidPreflight(ctx, true)
	defer done()
	if err != nil {
		return err
	}
	aab, err := r.bundle(key, java)
	if err != nil {
		return err
	}

	r.l.Step("Uploading to Google Play")
	edit, err := api.OpenEdit(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			r.l.Info("discarding the unfinished edit: nothing changed on Play")
			api.DeleteEdit(ctx, edit)
		}
	}()
	code, sum, err := api.UploadBundle(ctx, edit, aab)
	if err != nil {
		return err
	}
	r.l.OK("uploaded versionCode %d (sha256 %s…)", code, sum[:min(12, len(sum))])
	if code != int64(r.v.Build) {
		r.l.Warn("the bundle's versionCode is %d, not %d: build.gradle should take relix.versionCode, or set android.version_file", code, r.v.Build)
	}
	name := fmt.Sprintf("%s (%d)", r.v.Full, code)
	rel := play.Release{Name: name, Status: a.ReleaseStatus, Code: code, Notes: a.ReleaseNotes, Language: a.Language, Fraction: rollout}
	err = api.Release(ctx, edit, a.Track, rel)
	var pe *play.Error
	if errors.As(err, &pe) && strings.Contains(strings.ToLower(pe.Msg), "draft app") {
		r.l.Warn("the app has never been published, and Play takes only draft releases until it is")
		r.l.Hint("retrying as a draft; roll it out in the Play Console once the store listing is complete")
		rel.Status = "draft"
		err = api.Release(ctx, edit, a.Track, rel)
	}
	if err != nil {
		return err
	}
	r.l.OK("release %q on track %q as %s", name, a.Track, rel.Status)
	if cmd.Bool("listing") {
		if err := api.UpdateListing(ctx, edit, r.cfg.Abs(a.Listing), a.Language, play.Contact{Email: a.ContactEmail, Website: a.ContactWebsite}, false); err != nil {
			return err
		}
	} else {
		r.l.Skip("store listing left as it is (--listing sends %s with the release)", a.Listing)
	}
	if err := api.Commit(ctx, edit); err != nil {
		return err
	}
	committed = true
	r.l.OK("committed: %s is on the %s track, and Play reviews the changes", name, a.Track)
	if rel.Status == "draft" {
		r.l.Info("it is a draft: Play Console > Testing > %s > Edit release > Review > Start rollout", a.Track)
	}
	return nil
}

func androidListing(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "android-listing", 2)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	dry := cmd.Bool("dry-run")
	a := r.cfg.Android
	r.l.Title("The Google Play store listing%s", map[bool]string{true: " (dry run: nothing changes)"}[dry])
	r.l.Step("Google Play")
	api, err := r.play()
	if err != nil {
		return err
	}
	edit, err := api.OpenEdit(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			api.DeleteEdit(ctx, edit)
		}
	}()
	r.l.Step("Listing, contact details and images")
	if err := api.UpdateListing(ctx, edit, r.cfg.Abs(a.Listing), a.Language, play.Contact{Email: a.ContactEmail, Website: a.ContactWebsite}, dry); err != nil {
		return err
	}
	if dry {
		r.l.OK("dry run: nothing was sent")
		return nil
	}
	if err := api.Commit(ctx, edit); err != nil {
		return err
	}
	committed = true
	r.l.OK("committed and sent for review")
	return nil
}

func androidReport(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "android-report", 4)
	if err != nil {
		return err
	}
	r.l.ToStderr()
	defer func() { err = r.l.Done(err) }()
	format := cmd.String("format")
	if format != "md" && format != "json" {
		return fmt.Errorf("--format %q: md or json", format)
	}
	r.l.Title("Reading the Google Play Console")
	r.l.Step("Signing in")
	api, err := r.play()
	if err != nil {
		return err
	}
	rep, err := api.Report(ctx, max(1, int(cmd.Int("days"))))
	if rep == nil {
		return err
	}
	text := rep.Markdown()
	if format == "json" {
		text = string(rep.JSON())
	}
	if dir, derr := r.work("reports"); derr == nil {
		os.WriteFile(filepath.Join(dir, r.l.Stamp()+"."+format), []byte(text), 0o600)
	}
	fmt.Print(text)
	return err
}

func androidKeystore(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "android-keystore", 2)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Making the Android upload key")
	r.l.Step("Generating the key")
	java, _ := gradle.JavaHome()
	s := r.cfg.Android.Signing
	path := r.cfg.Abs(s.Keystore)
	if fileExists(r.cfg.VaultPath()) {
		// Made in a private temporary folder, then moved into the vault.
		tmp, err := os.MkdirTemp("", "relix-key-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		path = filepath.Join(tmp, "upload.jks")
	}
	pass, err := gradle.MakeKey(r.l, java, path, s.Alias, r.cfg.App.Name)
	if err != nil {
		return err
	}
	fp, err := gradle.Fingerprint(r.l, java, gradle.Key{Keystore: path, Alias: s.Alias, Password: pass})
	if err != nil {
		return err
	}
	r.l.OK("alias %q, RSA 4096, valid ~27 years, SHA-256 %s", s.Alias, fp)

	r.l.Step("Saving it")
	if !fileExists(r.cfg.VaultPath()) {
		if err := config.Edit(r.cfg.Path, func(e *config.Config) error {
			e.Android.Signing.Password, e.Android.Signing.KeyPassword = pass, ""
			return nil
		}); err != nil {
			return err
		}
		r.l.OK("%s, its password in %s", r.cfg.Rel(path), r.cfg.Rel(r.cfg.Path))
		r.l.Warn("both are in the clear: `relix vault init` encrypts them")
		r.l.Warn("BACK UP the key and its password in your password manager now")
		return nil
	}
	v, err := openVault(cmd, r.cfg)
	if err != nil {
		return err
	}
	defer v.Close()
	jks, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	v.Set(config.SlotKeystore, jks)
	v.Set(config.SlotKeystorePassword, []byte(pass))
	delete(v.Secrets, config.SlotKeyPassword)
	clear(jks)
	if err := saveVault(r.cfg, v); err != nil {
		return err
	}
	r.l.OK("the key and its password are in the vault; nothing of it is left in the clear")
	r.l.Warn("BACK UP the key: `relix vault get %s --out upload.jks` into your password manager", config.SlotKeystore)
	r.l.Hint("losing it means asking Play support to reset the upload key before the next release")
	return nil
}

func mbOf(n int) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }
