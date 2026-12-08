package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/appstore"
	"ella.to/relix/internal/xcode"
)

func iosCommand() *cli.Command {
	return &cli.Command{
		Name:  "ios",
		Usage: "build, upload, submit and inspect the iOS app (App Store Connect)",
		Commands: []*cli.Command{
			{
				Name:  "release",
				Usage: "build, sign, upload, wait for processing and hand to TestFlight; optionally screenshots and App Review",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "no-wait", Usage: "don't wait for Apple to process the build (then no TestFlight or submit)"},
					&cli.BoolFlag{Name: "screenshots", Usage: "upload the screenshots to the version being prepared"},
					&cli.BoolFlag{Name: "submit", Usage: "attach the build to the version being prepared and send it to App Review"},
					&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "don't ask before submitting"},
				},
				Action: iosRelease,
			},
			{
				Name:   "build",
				Usage:  "archive and sign only, to check the build and signing (no upload)",
				Action: iosBuild,
			},
			{
				Name:   "status",
				Usage:  "where the app stands with App Review: versions, submissions, subscriptions, builds (read-only)",
				Action: iosStatus,
			},
			{
				Name:  "screenshots",
				Usage: "upload ios.screenshots to the version being prepared",
				Flags: []cli.Flag{&cli.BoolFlag{Name: "dry-run", Usage: "say what would change, and change nothing"}},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return iosScreenshots(ctx, cmd)
				},
			},
			{
				Name:  "submit",
				Usage: "attach a processed build to the version being prepared and send it to App Review",
				Flags: []cli.Flag{
					&cli.IntFlag{Name: "build", Usage: "the build number (default: the newest processed build)"},
					&cli.BoolFlag{Name: "dry-run", Usage: "say what would be submitted, and change nothing"},
					&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "don't ask first"},
				},
				Action: iosSubmit,
			},
		},
	}
}

// iosPreflight: the settings, Xcode, and App Store Connect (bundle ID
// registered, the app, a build number above the last upload).
func (r *run) iosPreflight(ctx context.Context) (*appstore.Client, appstore.Resource, error) {
	r.l.Step("Settings")
	if err := r.unlock(); err != nil {
		return nil, appstore.Resource{}, err
	}
	if !r.cfg.IOS.Enabled {
		return nil, appstore.Resource{}, errors.New("ios.enabled is false in " + r.cfg.Rel(r.cfg.Path))
	}
	if n := r.l.Settings(r.cfg.IOSSettings()); n > 0 {
		return nil, appstore.Resource{}, fmt.Errorf("%d iOS setting(s) missing in %s", n, r.cfg.Rel(r.cfg.Path))
	}
	if err := r.version(); err != nil {
		return nil, appstore.Resource{}, err
	}
	xc, err := xcode.Check(r.l)
	if err != nil {
		return nil, appstore.Resource{}, err
	}
	r.l.OK("%s", xc)

	r.l.Step("App Store Connect")
	key, err := r.cfg.ASCKey()
	if err != nil {
		return nil, appstore.Resource{}, err
	}
	api, err := appstore.New(r.l, r.cfg.IOS.API.KeyID, r.cfg.IOS.API.IssuerID, key)
	if err != nil {
		return nil, appstore.Resource{}, err
	}
	if err := api.EnsureBundleID(ctx, r.cfg.IOS.BundleID, r.cfg.App.Name); err != nil {
		return api, appstore.Resource{}, err
	}
	api, app, err := r.asc(ctx)
	if err != nil {
		return api, app, err
	}
	last, when, err := api.LatestBuild(ctx, app.ID)
	if err != nil {
		return api, app, err
	}
	if n, _ := strconv.Atoi(last); last != "" && r.v.Build <= n {
		return api, app, fmt.Errorf("build %d is not above the last upload, %s (%s): commit, or set RELIX_BUILD=%d (or raise version.build_offset)", r.v.Build, last, when, n+1)
	}
	r.l.OK("build %d is above the last upload (%s)", r.v.Build, orNone(last))
	return api, app, nil
}

// archive runs the hook and archives; the API key is put in a file for
// xcodebuild when it came from the environment.
func (r *run) archive() (xcode.Archive, xcode.Auth, string, func(), error) {
	done := func() {}
	work, err := r.work("ios")
	if err != nil {
		return xcode.Archive{}, xcode.Auth{}, work, done, err
	}
	i := r.cfg.IOS
	keyPath := r.cfg.Abs(i.API.KeyFile)
	if i.API.Key != "" {
		keyPath = filepath.Join(work, "AuthKey_"+i.API.KeyID+".p8")
		pem, _ := r.cfg.ASCKey()
		if err := os.WriteFile(keyPath, pem, 0o600); err != nil {
			return xcode.Archive{}, xcode.Auth{}, work, done, err
		}
		done = func() { os.Remove(keyPath) }
	}
	auth := xcode.Auth{KeyPath: keyPath, KeyID: i.API.KeyID, IssuerID: i.API.IssuerID}

	r.l.Step("Before the build")
	if err := r.prepare("ios", i.VersionFile, r.cfg.Hooks.BeforeIOS); err != nil {
		return xcode.Archive{}, auth, work, done, err
	}

	r.l.Step("Archiving, signing and provisioning")
	r.l.Info("Xcode signs automatically with team %s: it makes or renews the certificate and profile through the API key", i.TeamID)
	proj, ws := "", ""
	if i.Workspace != "" {
		ws = r.cfg.Abs(i.Workspace)
	} else {
		proj = r.cfg.Abs(i.Project)
	}
	a, err := xcode.ArchiveApp(r.l, xcode.Options{
		Root: r.cfg.Root, Project: proj, Workspace: ws, Scheme: i.Scheme, Configuration: i.Configuration,
		TeamID: i.TeamID, BundleID: i.BundleID, StoreVersion: r.v.Store, Build: r.v.Build,
		WorkDir: work, Auth: auth,
	})
	return a, auth, work, done, err
}

func iosBuild(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "ios-build", 4)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Building %s for iOS (no upload)", r.cfg.App.Name)
	if _, _, err := r.iosPreflight(ctx); err != nil {
		return err
	}
	a, _, _, done, err := r.archive()
	defer done()
	if err == nil {
		r.l.Info("archive: %s", r.cfg.Rel(a.Path))
	}
	return err
}

func iosRelease(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "ios-release", 9)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Releasing %s to the App Store", r.cfg.App.Name)
	api, app, err := r.iosPreflight(ctx)
	if err != nil {
		return err
	}
	a, auth, work, done, err := r.archive()
	defer done()
	if err != nil {
		return err
	}

	r.l.Step("Uploading to App Store Connect")
	if err := xcode.Upload(r.l, r.cfg.Root, a, r.cfg.IOS.TeamID, work, auth); err != nil {
		return err
	}
	r.l.OK("uploaded %s, build %d", r.v.Store, r.v.Build)

	r.l.Step("Waiting for Apple to process the build")
	wait := time.Duration(r.cfg.IOS.WaitMinutes) * time.Minute
	if cmd.Bool("no-wait") || wait == 0 {
		r.l.Skip("not waiting: the build shows in TestFlight once Apple is done (`relix ios status`)")
		if cmd.Bool("submit") {
			r.l.Warn("--submit needs the processed build: run `relix ios submit` once it is")
		}
		return nil
	}
	build, err := api.WaitBuild(ctx, app.ID, r.v.Store, r.v.Build, wait)
	if err != nil {
		return err
	}
	r.l.OK("build %d is processed (id %s)", r.v.Build, build.ID)

	r.l.Step("TestFlight")
	if len(r.cfg.IOS.Groups) == 0 {
		r.l.Skip("no ios.testflight_groups: internal testers get it if their group distributes automatically")
	} else if err := api.Distribute(ctx, app.ID, build.ID, r.cfg.IOS.Groups); err != nil {
		return err
	}

	r.l.Step("Screenshots")
	if !cmd.Bool("screenshots") {
		r.l.Skip("left as they are (--screenshots uploads %s)", r.cfg.IOS.Screenshots)
	} else if err := r.uploadShots(ctx, api, app, false); err != nil {
		return err
	}

	r.l.Step("App Review")
	if !cmd.Bool("submit") {
		r.l.Skip("not submitted (--submit, or later `relix ios submit`)")
		return nil
	}
	return r.submit(ctx, api, app, r.v.Build, false, cmd.Bool("yes"))
}

func iosStatus(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "ios-status", 1)
	if err != nil {
		return err
	}
	r.l.ToStderr()
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Reading App Store Connect")
	r.l.Step("App Store Connect")
	api, app, err := r.asc(ctx)
	if err != nil {
		return err
	}
	md, err := api.Status(ctx, app)
	if err != nil {
		return err
	}
	fmt.Print(md)
	return nil
}

func iosScreenshots(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "ios-screenshots", 2)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	dry := cmd.Bool("dry-run")
	r.l.Title("App Store screenshots%s", map[bool]string{true: " (dry run: nothing changes)"}[dry])
	r.l.Step("App Store Connect")
	api, app, err := r.asc(ctx)
	if err != nil {
		return err
	}
	r.l.Step("Screenshots")
	return r.uploadShots(ctx, api, app, dry)
}

// uploadShots sends ios.screenshots to the version being prepared.
func (r *run) uploadShots(ctx context.Context, api *appstore.Client, app appstore.Resource, dry bool) error {
	v, err := api.EditableVersion(ctx, app.ID)
	if err != nil {
		return err
	}
	loc, err := api.Localization(ctx, app, v, r.cfg.IOS.Locale)
	if err != nil {
		return err
	}
	r.l.OK("version %s (%s), localization %s", v.Str("versionString"), appstore.State(v), loc.Str("locale"))
	plans, err := api.PlanShots(ctx, loc, r.cfg.Abs(r.cfg.IOS.Screenshots))
	if err != nil {
		return err
	}
	switch {
	case len(plans) == 0:
		r.l.OK("App Store Connect has every screenshot already")
		return nil
	case dry:
		r.l.OK("dry run: %d set(s) would change; nothing was sent", len(plans))
		return nil
	}
	for _, p := range plans {
		if err := api.UploadShots(ctx, loc, p); err != nil {
			return err
		}
		r.l.OK("%s: %d screenshots uploaded, in order", p.Display.Type, len(p.Shots))
	}
	return nil
}

func iosSubmit(ctx context.Context, cmd *cli.Command) (err error) {
	r, err := start(cmd, "ios-submit", 2)
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Submitting %s to App Review", r.cfg.App.Name)
	r.l.Step("App Store Connect")
	api, app, err := r.asc(ctx)
	if err != nil {
		return err
	}
	r.l.Step("Submitting")
	return r.submit(ctx, api, app, int(cmd.Int("build")), cmd.Bool("dry-run"), cmd.Bool("yes"))
}

// submit pairs the editable version with build (0: the newest processed)
// and sends it to App Review, after asking.
func (r *run) submit(ctx context.Context, api *appstore.Client, app appstore.Resource, build int, dry, yes bool) error {
	p, err := api.PlanSubmit(ctx, app.ID, build)
	if err != nil {
		return err
	}
	r.l.Info("version %s (%s) with build %s (%s)", p.Version.Str("versionString"), appstore.State(p.Version), p.Build.Str("version"), p.BuildVersion)
	if p.RenameVersion {
		r.l.Info("the version's number becomes %s, the build's: a build is offered only for its own version number", p.BuildVersion)
	}
	r.l.Hint("App Review also needs, in App Store Connect: the description, keywords, support and privacy URLs,")
	r.l.Hint("the age rating, App Privacy, and sign-in details for review if the app has accounts")
	if dry {
		r.l.OK("dry run: nothing was changed")
		return nil
	}
	if !confirm(yes, fmt.Sprintf("Send %s %s (build %s) to App Review?", app.Str("name"), p.BuildVersion, p.Build.Str("version"))) {
		return errors.New("not submitted")
	}
	return api.Submit(ctx, app.ID, p)
}

func orNone(s string) string {
	if s == "" {
		return "none yet"
	}
	return s
}
