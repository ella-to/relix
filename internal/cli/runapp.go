package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/out"
	"ella.to/relix/internal/sim"
	"ella.to/relix/internal/xcode"
)

func runCommand() *cli.Command {
	return &cli.Command{
		Name:      "run",
		Usage:     "build the app and run it on an iOS simulator or Android emulator (made and booted when needed)",
		Category:  catDevelop,
		ArgsUsage: "[ios|android]",
		Description: `Builds a debug build, picks a device (a running one first), makes one for
the OS version when there is none, boots it, installs the app and starts it.

  relix run ios                       the newest iOS installed, a plain iPhone
  relix run android --os 14           Android 14 (API 34)
  relix run ios --model "iPad Air"    an iPad
  relix run --device Pixel_9_API_35 --logs

Without a platform, every platform the config enables (or the one
--device is). Hooks run first,
with RELIX_RUN=1 set (hooks.before_ios, hooks.before_android).`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "device", Aliases: []string{"d"}, Usage: "the device, by name or ID (relix devices lists them)"},
			&cli.StringFlag{Name: "os", Usage: "the OS version: iOS 18.2 (or 18), Android 15 (or API 35); made when missing"},
			&cli.StringFlag{Name: "model", Usage: "the kind of device: \"iPhone 17 Pro\", pixel_9"},
			&cli.BoolFlag{Name: "logs", Usage: "follow the app's output until Ctrl-C"},
			&cli.BoolFlag{Name: "headless", Usage: "no simulator window (on by itself with --ci)"},
			&cli.BoolFlag{Name: "no-hooks", Usage: "don't run hooks.before_ios / before_android"},
		},
		Action: runApp,
		Commands: []*cli.Command{
			{
				Name: sim.IOS, Usage: "build with Xcode and run on an iOS simulator",
				Flags:  []cli.Flag{&cli.StringFlag{Name: "configuration", Value: "Debug", Usage: "the Xcode build configuration"}},
				Action: runApp,
			},
			{
				Name: sim.Android, Usage: "build with Gradle and run on an Android emulator",
				Flags:  []cli.Flag{&cli.StringFlag{Name: "variant", Value: "debug", Usage: "the Gradle build variant (debug, freeDebug, ...)"}},
				Action: runApp,
			},
		},
	}
}

func runApp(ctx context.Context, cmd *cli.Command) (err error) {
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	if p := platformOf(cmd); p != "" {
		ps = []string{p}
	}
	if cmd.String("device") != "" && len(ps) > 1 && cmd.Args().Len() == 0 {
		d, _, err := findDevice(cmd.String("device"))
		if err != nil {
			return err
		}
		ps = []string{d.Platform}
	}
	r, err := start(cmd, "run", 3*len(ps))
	if err != nil {
		return err
	}
	defer func() { err = r.l.Done(err) }()
	if cmd.Args().Len() == 0 && cmd.String("device") == "" && platformOf(cmd) == "" {
		ps = slicesFilter(ps, func(p string) bool {
			return p == sim.IOS && r.cfg.IOS.Enabled || p == sim.Android && r.cfg.Android.Enabled
		})
		r.l.Steps(3 * len(ps))
	}
	if len(ps) == 0 {
		return errors.New("neither ios.enabled nor android.enabled is true in " + r.cfg.Rel(r.cfg.Path))
	}
	if cmd.Bool("logs") && len(ps) > 1 {
		return errors.New("--logs follows one app: say which platform, relix run ios --logs")
	}
	var names []string
	for _, p := range ps {
		names = append(names, platformName[p])
	}
	r.l.Title("Running %s on %s", r.cfg.App.Name, strings.Join(names, " and "))
	if err := r.version(); err != nil {
		r.l.Skip("no version from git (%v): the build gets none", err)
	}
	for _, p := range ps {
		if p == sim.IOS {
			err = r.runIOS(cmd)
		} else {
			err = r.runAndroid(cmd)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func slicesFilter(in []string, keep func(string) bool) []string {
	var out []string
	for _, s := range in {
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}

// device picks the device to run on (made when none fits) and boots it.
func (r *run) device(cmd *cli.Command, p string) (sim.Device, inventory, error) {
	inv := take(p)
	if inv.err != nil {
		return sim.Device{}, inv, inv.err
	}
	v, err := sim.NormalizeOS(p, cmd.String("os"))
	if err != nil {
		return sim.Device{}, inv, err
	}
	d, ok, err := sim.Choose(inv.devices, p, cmd.String("device"), v, cmd.String("model"))
	if err != nil {
		return d, inv, err
	}
	if ok {
		r.l.Info("device: %s", d)
	} else {
		r.l.Info("no %s fits %s: making one", strings.TrimSuffix(platformTitle[p], "s"), or(strings.TrimSpace(cmd.String("os")+" "+cmd.String("model")), "the default"))
		if d, err = r.createDevice(p, inv, cmd.String("os"), cmd.String("model"), "", ""); err != nil {
			return d, inv, err
		}
	}
	d, err = r.bootDevice(d, inv, cmd.Bool("headless"))
	return d, inv, err
}

// runHook runs the platform's hook for a run, with RELIX_RUN=1 set.
func (r *run) runHook(cmd *cli.Command, platform, hook string) error {
	if hook == "" || cmd.Bool("no-hooks") {
		r.l.Skip("no hooks.before_%s to run", platform)
		return nil
	}
	env := append(r.v.Env(), "RELIX_PLATFORM="+platform, "RELIX_RUN=1")
	show := out.Matcher("error", "Error", "ERROR", "warning:")
	if err := r.l.Run("hook-"+platform, r.cfg.Root, env, show, "sh", "-c", hook); err != nil {
		return err
	}
	r.l.OK("hooks.before_%s done", platform)
	return nil
}

// runSettings checks the settings a run needs (no store keys).
func (r *run) runSettings(rows []out.Setting, keys ...string) error {
	var need []out.Setting
	for _, s := range rows {
		for _, k := range keys {
			if s.Key == k {
				need = append(need, s)
			}
		}
	}
	if n := r.l.Settings(need); n > 0 {
		return fmt.Errorf("%d setting(s) to fix in %s", n, r.cfg.Rel(r.cfg.Path))
	}
	return nil
}

func (r *run) runIOS(cmd *cli.Command) error {
	i := r.cfg.IOS
	r.l.Step("iOS: the simulator")
	if err := r.runSettings(r.cfg.IOSSettings(), "ios.bundle_id", "ios.project", "ios.workspace", "ios.scheme"); err != nil {
		return err
	}
	d, _, err := r.device(cmd, sim.IOS)
	if err != nil {
		return err
	}

	r.l.Step("iOS: building (%s)", or(cmd.String("configuration"), "Debug"))
	if err := r.runHook(cmd, sim.IOS, r.cfg.Hooks.BeforeIOS); err != nil {
		return err
	}
	opts := xcode.SimOptions{
		Root: r.cfg.Root, Scheme: i.Scheme, Configuration: or(cmd.String("configuration"), "Debug"),
		BundleID: i.BundleID, Device: d.ID,
		DerivedData: filepath.Join(r.cfg.BuildDir(), "run", "ios"),
	}
	if i.Workspace != "" {
		opts.Workspace = r.cfg.Abs(i.Workspace)
	} else {
		opts.Project = r.cfg.Abs(i.Project)
	}
	app, err := xcode.BuildForSimulator(r.l, opts)
	if err != nil {
		return err
	}
	r.l.OK("built %s", r.cfg.Rel(app))

	r.l.Step("iOS: installing and starting")
	r.l.Begin("installing on %s", d.Name)
	if err := sim.InstallIOS(r.l, d, app); err != nil {
		return err
	}
	r.l.OK("installed")
	id := or(xcode.BundleIDOf(r.l, app), i.BundleID)
	r.l.Begin("starting %s", id)
	if cmd.Bool("logs") {
		r.l.OK("starting %s", id)
		return sim.LaunchIOS(r.l, d, id, true)
	}
	if err := sim.LaunchIOS(r.l, d, id, false); err != nil {
		return err
	}
	r.l.OK("%s is running on %s", id, d.Name)
	return nil
}

func (r *run) runAndroid(cmd *cli.Command) error {
	a := r.cfg.Android
	r.l.Step("Android: the emulator")
	if err := r.runSettings(r.cfg.AndroidSettings(false), "android.package", "android.project"); err != nil {
		return err
	}
	d, inv, err := r.device(cmd, sim.Android)
	if err != nil {
		return err
	}

	r.l.Step("Android: building (%s)", or(cmd.String("variant"), "debug"))
	if err := r.runHook(cmd, sim.Android, r.cfg.Hooks.BeforeAndroid); err != nil {
		return err
	}
	apk, err := gradle.Assemble(r.l, gradle.Options{
		Project: r.cfg.Abs(a.Project), Module: a.Module, Java: inv.tools.Java, SDK: inv.tools.SDK,
		VersionName: r.v.Full, VersionCode: r.v.Build,
	}, or(cmd.String("variant"), "debug"))
	if err != nil {
		return err
	}
	r.l.OK("built %s", r.cfg.Rel(apk))

	r.l.Step("Android: installing and starting")
	r.l.Begin("installing on %s (%s)", d.Name, d.Serial)
	if err := sim.InstallAndroid(r.l, inv.tools, d, apk); err != nil {
		return err
	}
	r.l.OK("installed")
	pkg := or(sim.PackageOf(inv.tools, apk), a.Package)
	r.l.Begin("starting %s", pkg)
	if cmd.Bool("logs") {
		r.l.OK("starting %s", pkg)
		return sim.LaunchAndroid(r.l, inv.tools, d, pkg, true)
	}
	if err := sim.LaunchAndroid(r.l, inv.tools, d, pkg, false); err != nil {
		return err
	}
	r.l.OK("%s is running on %s", pkg, d.Name)
	return nil
}
