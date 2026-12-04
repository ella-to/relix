package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/appstore"
	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/play"
	"ella.to/relix/internal/vault"
	"ella.to/relix/internal/xcode"
)

func doctorCommand() *cli.Command {
	return &cli.Command{
		Name:  "doctor",
		Usage: "check every setting, tool, credential and store asset, signing in to both stores; changes nothing",
		Action: func(ctx context.Context, cmd *cli.Command) (err error) {
			r, err := start(cmd, "doctor", 4)
			if err != nil {
				return err
			}
			defer func() { r.l.Done(err) }()
			r.l.Title("Checking %s (%s)", r.cfg.App.Name, r.cfg.Rel(r.cfg.Path))
			var problems []error
			problems = append(problems, r.doctorVault())
			if r.version() != nil {
				r.l.Warn("not a git repository with a commit: releases are numbered from git")
			}
			if r.cfg.IOS.Enabled {
				problems = append(problems, r.doctorIOS(ctx))
			}
			if r.cfg.Android.Enabled {
				problems = append(problems, r.doctorAndroid(ctx))
			}
			return errors.Join(problems...)
		},
	}
}

// doctorVault checks the vault without its passphrase, then unlocks it,
// and finds secrets still lying in the clear.
func (r *run) doctorVault() error {
	plain := r.cfg.Plaintext()
	if !fileExists(r.cfg.VaultPath()) {
		if len(plain) > 0 {
			r.l.Warn("%d secret(s) are in the clear in the project; `relix vault init` encrypts them", len(plain))
		}
		return nil
	}
	raw, err := os.ReadFile(r.cfg.VaultPath())
	if err != nil {
		return err
	}
	if _, err := vault.Verify(raw, r.cfg.Vault.Fingerprint); err != nil {
		r.l.Warn("vault: %v", err)
		return err
	}
	r.l.OK("vault %s: ML-DSA-65 signature valid, fingerprint pinned", r.cfg.Rel(r.cfg.VaultPath()))
	for slot := range plain {
		r.l.Warn("%s is also in the clear (a file, or a password in the config): delete it once it's backed up", slot)
	}
	return r.unlock()
}

func (r *run) doctorIOS(ctx context.Context) error {
	r.l.Step("iOS: settings and Xcode")
	if n := r.l.Settings(r.cfg.IOSSettings()); n > 0 {
		return errors.New("iOS settings missing")
	}
	xc, err := xcode.Check(r.l)
	if err != nil {
		return err
	}
	r.l.OK("%s", xc)

	r.l.Step("iOS: App Store Connect")
	api, app, err := r.asc(ctx)
	if err != nil {
		return err
	}
	last, when, err := api.LatestBuild(ctx, app.ID)
	if err != nil {
		return err
	}
	if n, _ := strconv.Atoi(last); last != "" && r.v.Build > 0 && r.v.Build <= n {
		r.l.Warn("the next build, %d, is not above the last upload %s: raise version.build_offset by %d", r.v.Build, last, n-r.v.Build+1)
	} else {
		r.l.OK("last upload: build %s %s", orNone(last), when)
	}
	shots := r.cfg.Abs(r.cfg.IOS.Screenshots)
	any := false
	for _, d := range appstore.Displays {
		s, err := appstore.ReadShots(filepath.Join(shots, d.Dir), d)
		if err != nil {
			return err
		}
		if len(s) > 0 {
			any = true
			r.l.OK("screenshots %s: %d, sizes right", d.Dir, len(s))
		}
	}
	if !any {
		r.l.Warn("no screenshots in %s/iphone-6.9 (the App Store requires that set)", r.cfg.Rel(shots))
	}
	return nil
}

func (r *run) doctorAndroid(ctx context.Context) error {
	r.l.Step("Android: settings and the upload key")
	if n := r.l.Settings(r.cfg.AndroidSettings(true)); n > 0 {
		return errors.New("Android settings missing")
	}
	if gradle.SDK() == "" {
		return errors.New("no Android SDK found: install Android Studio, or set ANDROID_HOME")
	}
	_, _, done, err := r.key()
	done()
	if err != nil {
		return err
	}

	r.l.Step("Android: Google Play")
	api, err := r.play()
	if err != nil {
		return err
	}
	edit, err := api.OpenEdit(ctx)
	if err != nil {
		return err
	}
	defer api.DeleteEdit(ctx, edit)
	r.l.OK("signed in as %s; app %s found", api.Email(), r.cfg.Android.Package)
	top, err := api.HighestVersionCode(ctx, edit)
	if err != nil {
		return err
	}
	api.DescribeTrack(ctx, edit, r.cfg.Android.Track)
	if r.v.Build > 0 && int64(r.v.Build) <= top {
		r.l.Warn("the next versionCode, %d, is not above %d: raise version.build_offset by %d", r.v.Build, top, top-int64(r.v.Build)+1)
	} else {
		r.l.OK("highest versionCode uploaded: %d", top)
	}
	dir := r.cfg.Abs(r.cfg.Android.Listing)
	if _, err := play.ReadText(dir, r.cfg.Android.Language); err != nil {
		r.l.Warn("store listing: %v", err)
	} else if sets, err := play.ReadImages(dir); err != nil {
		r.l.Warn("store listing: %v", err)
	} else {
		r.l.OK("store listing in %s: texts and %d image sets, all within Play's limits", r.cfg.Rel(dir), len(sets))
	}
	return nil
}
