package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/config"
	"ella.to/relix/internal/out"
	"ella.to/relix/internal/sim"
)

func devicesCommand() *cli.Command {
	osFlag := &cli.StringFlag{Name: "os", Usage: "the OS version: iOS 18.2 (or 18), Android 15 (or its API level, 35); default: the newest installed"}
	modelFlag := &cli.StringFlag{Name: "model", Usage: "the device: \"iPhone 17 Pro\", pixel_9 (relix devices models lists them); default: the newest plain iPhone or Pixel"}
	tagFlag := &cli.StringFlag{Name: "tag", Usage: "Android: the system image's kind: google_apis_playstore (default), google_apis, default"}
	return &cli.Command{
		Name:      "devices",
		Usage:     "iOS simulators and Android emulators: list, create for an OS version, boot, shut down, delete, free disk space",
		ArgsUsage: "[ios|android]",
		Description: `Needs no project. Without a command, lists the devices.

  relix devices                                 both platforms' devices
  relix devices os                              the OS versions installed to make devices with
  relix devices download android --os 16        get another
  relix devices create ios --os 18 --model "iPhone 16 Pro"
  relix devices boot "iPhone 16 Pro (iOS 18.2)"
  relix devices delete Pixel_9_API_35
  relix devices space                           what each takes on disk, and when it was last used
  relix devices prune --images                  delete the unused ones, and OS versions no device uses

relix run makes and boots a device by itself when it needs one.`,
		Action: devicesList,
		Commands: append([]*cli.Command{
			{Name: "list", Aliases: []string{"ls"}, Usage: "the devices, running ones marked ●", ArgsUsage: "[ios|android]", Action: devicesList},
			{Name: "os", Aliases: []string{"runtimes"}, Usage: "the OS versions installed to make devices with, and how to get more", ArgsUsage: "[ios|android]", Action: devicesOS},
			{Name: "models", Usage: "the kinds of device to make (iPhones, iPads; Pixel and other profiles)", ArgsUsage: "ios|android", Flags: []cli.Flag{osFlag}, Action: devicesModels},
			{Name: "download", Usage: "download an OS version for devices (a few GB)", ArgsUsage: "ios|android", Flags: []cli.Flag{osFlag, tagFlag}, Action: devicesDownload},
			{
				Name: "create", Usage: "make a device for an OS version", ArgsUsage: "ios|android",
				Flags:  []cli.Flag{osFlag, modelFlag, tagFlag, &cli.StringFlag{Name: "name", Usage: "its name (default: the model and the OS)"}},
				Action: devicesCreate,
			},
			{
				Name: "boot", Usage: "start a device and wait until it's ready", ArgsUsage: "NAME|ID",
				Flags:  []cli.Flag{&cli.BoolFlag{Name: "headless", Usage: "no window (on by itself with --ci)"}},
				Action: devicesBoot,
			},
			{Name: "shutdown", Aliases: []string{"stop"}, Usage: "stop a running device", ArgsUsage: "NAME|ID", Action: devicesShutdown},
			{
				Name: "delete", Aliases: []string{"rm", "destroy"}, Usage: "delete devices, with their apps and data", ArgsUsage: "NAME|ID...",
				Flags:  []cli.Flag{&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "don't ask"}},
				Action: devicesDelete,
			},
		}, spaceCommands()...),
	}
}

// platformsOf reads [ios|android|ios,android ...]; none is both.
func platformsOf(args []string) ([]string, error) {
	var ps []string
	for _, a := range args {
		for _, p := range strings.Split(strings.ToLower(a), ",") {
			switch p {
			case sim.IOS, sim.Android:
				ps = append(ps, p)
			case "":
			default:
				return nil, fmt.Errorf("%q: the platform is ios or android", p)
			}
		}
	}
	if len(ps) == 0 {
		return []string{sim.IOS, sim.Android}, nil
	}
	return ps, nil
}

// onePlatform reads the one platform a command needs.
func onePlatform(cmd *cli.Command) (string, error) {
	if cmd.Args().Len() != 1 {
		return "", fmt.Errorf("say which platform: relix devices %s ios|android", cmd.Name)
	}
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil || len(ps) != 1 {
		return "", fmt.Errorf("say one platform: ios or android")
	}
	return ps[0], nil
}

// inventory is what one platform has: its OS versions and devices, or why
// it can't run devices here.
type inventory struct {
	platform string
	runtimes []sim.Runtime
	devices  []sim.Device
	tools    sim.AndroidTools
	err      error
}

func take(platform string) inventory {
	inv := inventory{platform: platform}
	if platform == sim.IOS {
		inv.runtimes, inv.devices, inv.err = sim.IOSList()
		return inv
	}
	inv.tools, inv.err = sim.AndroidReady()
	if inv.err == nil {
		inv.runtimes, inv.devices = sim.AndroidList(inv.tools)
	}
	return inv
}

// everything is every platform's devices, for finding one by name.
func everything() ([]sim.Device, map[string]inventory) {
	var all []sim.Device
	invs := map[string]inventory{}
	for _, p := range []string{sim.IOS, sim.Android} {
		inv := take(p)
		invs[p] = inv
		all = append(all, inv.devices...)
	}
	return all, invs
}

var platformName = map[string]string{sim.IOS: "iOS", sim.Android: "Android"}

var platformTitle = map[string]string{sim.IOS: "iOS simulators", sim.Android: "Android emulators"}

// problem prints why a platform can't run devices, and what to do.
func problem(w *tabwriter.Writer, err error) {
	fmt.Fprintf(w, "  %s\n", out.Paint(os.Stdout, out.StyleFail, "✗ "+err.Error()))
	var a *out.Advice
	if errors.As(err, &a) {
		for _, d := range a.Do {
			fmt.Fprintf(w, "    %s\n", d)
		}
		if a.URL != "" {
			fmt.Fprintf(w, "    ↗ %s\n", out.Paint(os.Stdout, out.StyleLink, a.URL))
		}
	}
}

func devicesList(ctx context.Context, cmd *cli.Command) error {
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	defer w.Flush()
	for i, p := range ps {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, out.Paint(os.Stdout, out.StyleBold, platformTitle[p]))
		inv := take(p)
		switch {
		case inv.err != nil:
			problem(w, inv.err)
			continue
		case len(inv.devices) == 0:
			fmt.Fprintf(w, "  none yet: relix devices create %s\n", p)
			continue
		}
		for _, d := range inv.devices {
			mark, state := " ", out.Paint(os.Stdout, out.StyleDim, "stopped")
			if d.Running {
				mark, state = out.Paint(os.Stdout, out.StyleOK, "●"), out.Paint(os.Stdout, out.StyleOK, "running")
			}
			osName, id := "iOS "+d.OS, d.ID
			if p == sim.Android {
				osName, id = fmt.Sprintf("Android %s (API %d)", d.OS, d.API), d.Serial
			}
			fmt.Fprintf(w, "  %s %s\t%s\t%s\t%s\t%s\n", mark, d.Name, osName, d.Model, state, out.Paint(os.Stdout, out.StyleDim, id))
		}
	}
	return nil
}

func devicesOS(ctx context.Context, cmd *cli.Command) error {
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	defer w.Flush()
	for i, p := range ps {
		if i > 0 {
			fmt.Fprintln(w)
		}
		title := "iOS versions for simulators"
		if p == sim.Android {
			title = "Android system images for emulators (" + sim.HostABI() + ")"
		}
		fmt.Fprintln(w, out.Paint(os.Stdout, out.StyleBold, title))
		inv := take(p)
		if inv.err != nil {
			problem(w, inv.err)
			continue
		}
		if len(inv.runtimes) == 0 {
			fmt.Fprintln(w, "  none installed")
		}
		for _, r := range inv.runtimes {
			if p == sim.IOS {
				fmt.Fprintf(w, "  %s\t%d models\t%s\n", r.Name, len(r.Models), out.Paint(os.Stdout, out.StyleDim, r.ID))
			} else {
				fmt.Fprintf(w, "  Android %s (API %d)\t%s\t%s\n", r.Version, r.API, r.Tag, out.Paint(os.Stdout, out.StyleDim, r.ID))
			}
		}
		example := map[string]string{sim.IOS: "18.2", sim.Android: "16"}[p]
		fmt.Fprintf(w, "  %s\n", out.Paint(os.Stdout, out.StyleDim, "more: relix devices download "+p+" --os "+example))
	}
	return nil
}

func devicesModels(ctx context.Context, cmd *cli.Command) error {
	p, err := onePlatform(cmd)
	if err != nil {
		return err
	}
	inv := take(p)
	if inv.err != nil {
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
		problem(w, inv.err)
		w.Flush()
		return &out.Reported{Err: inv.err}
	}
	var models []sim.Model
	if p == sim.IOS {
		v, _ := sim.NormalizeOS(p, cmd.String("os"))
		rt, err := sim.PickRuntime(inv.runtimes, p, v)
		if err != nil {
			return err
		}
		fmt.Println(out.Paint(os.Stdout, out.StyleBold, "Devices on "+rt.Name))
		models = rt.Models
	} else {
		l := out.New("", "devices-models", 0, logOptions(cmd))
		if models, err = sim.AndroidModels(l, inv.tools); err != nil {
			return err
		}
		fmt.Println(out.Paint(os.Stdout, out.StyleBold, "Android device profiles"))
	}
	for _, m := range models {
		fmt.Println("  " + m.Name)
	}
	return nil
}

// devicesRun is a logged run for a devices command: in the project's
// logs when there is a project, else on the console only.
func devicesRun(cmd *cli.Command, name string, steps int) *run {
	cfg, _ := config.Load(cmd.String("config"))
	dir := ""
	if cfg != nil {
		dir = cfg.LogDir()
	}
	return newRun(cmd, cfg, out.New(dir, name, steps, logOptions(cmd)))
}

func devicesDownload(ctx context.Context, cmd *cli.Command) (err error) {
	p, err := onePlatform(cmd)
	if err != nil {
		return err
	}
	r := devicesRun(cmd, "devices-download", 1)
	defer func() { err = r.l.Done(err) }()
	inv := take(p)
	if inv.err != nil {
		return inv.err
	}
	v := cmd.String("os")
	if p == sim.IOS {
		r.l.Title("Downloading iOS %s for simulators", or(v, "(the newest)"))
		r.l.Step("Downloading through Xcode")
		if err := sim.DownloadIOS(r.l, v); err != nil {
			return err
		}
		r.l.OK("downloaded: relix devices create ios%s", flagIf("--os", v))
		return nil
	}
	if v == "" {
		return errors.New("say which Android version: --os 16 (or its API level, --os 36)")
	}
	api, err := sim.AndroidAPI(v)
	if err != nil {
		return err
	}
	pkg := sim.ImagePackage(api, cmd.String("tag"))
	r.l.Title("Downloading Android %s (API %d) for emulators", sim.AndroidVersion(api), api)
	r.l.Step("Downloading with sdkmanager")
	for _, rt := range inv.runtimes {
		if rt.ID == pkg {
			r.l.Skip("%s is already installed", pkg)
			return nil
		}
	}
	if err := sim.DownloadAndroid(r.l, inv.tools, pkg); err != nil {
		return err
	}
	r.l.OK("installed %s: relix devices create android --os %s", pkg, sim.AndroidVersion(api))
	return nil
}

func flagIf(flag, v string) string {
	if v == "" {
		return ""
	}
	return " " + flag + " " + v
}

func devicesCreate(ctx context.Context, cmd *cli.Command) (err error) {
	p, err := onePlatform(cmd)
	if err != nil {
		return err
	}
	r := devicesRun(cmd, "devices-create", 1)
	defer func() { err = r.l.Done(err) }()
	r.l.Title("Making an %s", strings.TrimSuffix(platformTitle[p], "s"))
	r.l.Step("Creating")
	d, err := r.createDevice(p, take(p), cmd.String("os"), cmd.String("model"), cmd.String("tag"), cmd.String("name"))
	if err != nil {
		return err
	}
	r.l.Hint("boot it: relix devices boot %s", out.QuoteAll([]string{d.Name})[0])
	return nil
}

// createDevice makes a device on the platform, saying what it made.
func (r *run) createDevice(p string, inv inventory, osVersion, model, tag, name string) (sim.Device, error) {
	if inv.err != nil {
		return sim.Device{}, inv.err
	}
	v, err := sim.NormalizeOS(p, osVersion)
	if err != nil {
		return sim.Device{}, err
	}
	osName := "the newest OS"
	if osVersion != "" {
		osName = platformName[p] + " " + osVersion
	}
	r.l.Begin("making a device: %s, %s", osName, or(model, "the default model"))
	var d sim.Device
	if p == sim.IOS {
		d, err = sim.CreateIOS(r.l, inv.runtimes, v, model, name)
	} else {
		d, err = sim.CreateAndroid(r.l, inv.tools, inv.runtimes, v, model, tag, name)
	}
	if err != nil {
		return d, err
	}
	r.l.OK("made %s", d)
	return d, nil
}

// bootDevice boots the device, in a window unless headless or in CI.
func (r *run) bootDevice(d sim.Device, inv inventory, headless bool) (sim.Device, error) {
	headless = headless || r.l.CI()
	what := "booting " + d.Name
	if d.Running {
		what = d.Name + " is running; waiting until it's ready"
	}
	r.l.Begin("%s", what)
	var err error
	if d.Platform == sim.IOS {
		err = sim.BootIOS(r.l, d, !headless)
	} else {
		logFile := filepath.Join(os.TempDir(), "relix-emulator-"+d.ID+".log")
		if r.cfg != nil {
			os.MkdirAll(r.cfg.LogDir(), 0o700)
			logFile = filepath.Join(r.cfg.LogDir(), r.l.Stamp()+"-emulator.log")
		}
		d, err = sim.BootAndroid(r.l, inv.tools, d, logFile, headless)
	}
	if err != nil {
		return d, err
	}
	d.Running = true
	r.l.OK("%s is ready", d)
	return d, nil
}

// findDevice is the device named name (or with that ID), on any platform.
func findDevice(name string) (sim.Device, inventory, error) {
	all, invs := everything()
	d, err := sim.Find(all, name)
	if err != nil {
		for _, inv := range invs {
			if inv.err != nil {
				err = fmt.Errorf("%w (%s can't be listed: %v)", err, platformTitle[inv.platform], inv.err)
			}
		}
		return d, inventory{}, err
	}
	return d, invs[d.Platform], nil
}

func devicesBoot(ctx context.Context, cmd *cli.Command) (err error) {
	if cmd.Args().Len() != 1 {
		return errors.New("say which device: relix devices boot NAME (relix devices lists them)")
	}
	r := devicesRun(cmd, "devices-boot", 1)
	defer func() { err = r.l.Done(err) }()
	r.l.Step("Booting")
	d, inv, err := findDevice(cmd.Args().First())
	if err != nil {
		return err
	}
	_, err = r.bootDevice(d, inv, cmd.Bool("headless"))
	return err
}

func devicesShutdown(ctx context.Context, cmd *cli.Command) (err error) {
	if cmd.Args().Len() != 1 {
		return errors.New("say which device: relix devices shutdown NAME")
	}
	r := devicesRun(cmd, "devices-shutdown", 1)
	defer func() { err = r.l.Done(err) }()
	r.l.Step("Shutting down")
	d, inv, err := findDevice(cmd.Args().First())
	if err != nil {
		return err
	}
	if !d.Running {
		r.l.Skip("%s isn't running", d.Name)
		return nil
	}
	r.l.Begin("shutting down %s", d)
	if d.Platform == sim.IOS {
		err = sim.ShutdownIOS(r.l, d)
	} else {
		err = sim.ShutdownAndroid(r.l, inv.tools, d)
	}
	if err != nil {
		return err
	}
	r.l.OK("%s is shut down", d.Name)
	return nil
}

func devicesDelete(ctx context.Context, cmd *cli.Command) (err error) {
	if cmd.Args().Len() == 0 {
		return errors.New("say which devices: relix devices delete NAME... (relix devices lists them)")
	}
	all, invs := everything()
	var doomed []sim.Device
	for _, name := range cmd.Args().Slice() {
		d, err := sim.Find(all, name)
		if err != nil {
			return err
		}
		doomed = append(doomed, d)
	}
	var names []string
	for _, d := range doomed {
		names = append(names, d.String())
	}
	if !confirm(cmd.Bool("yes"), "Delete "+strings.Join(names, ", ")+", with their apps and data?") {
		return errors.New("nothing deleted")
	}
	r := devicesRun(cmd, "devices-delete", 1)
	defer func() { err = r.l.Done(err) }()
	r.l.Step("Deleting")
	for _, d := range doomed {
		r.l.Begin("deleting %s", d)
		if d.Platform == sim.IOS {
			if d.Running {
				sim.ShutdownIOS(r.l, d)
			}
			err = sim.DeleteIOS(r.l, d)
		} else {
			err = sim.DeleteAndroid(r.l, invs[sim.Android].tools, d)
		}
		if err != nil {
			return err
		}
		r.l.OK("deleted %s", d.Name)
	}
	return nil
}
