package sim

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"ella.to/relix/internal/out"
)

// The pages to fix iOS simulators with.
const (
	URLXcode    = "https://apps.apple.com/app/xcode/id497799835"
	URLRuntimes = "https://developer.apple.com/documentation/xcode/installing-additional-simulator-runtimes"
)

// IOSReady says whether iOS simulators can run here, and if not, how to
// make them.
func IOSReady() error {
	if runtime.GOOS != "darwin" {
		return out.Fix(errors.New("iOS simulators run on macOS only"), "", "run iOS apps on a Mac")
	}
	if _, err := exec.LookPath("xcrun"); err != nil {
		return out.Fix(errors.New("Xcode is not installed"), URLXcode, "install Xcode from the App Store and open it once")
	}
	if o, err := exec.Command("xcrun", "simctl", "help").CombinedOutput(); err != nil {
		return out.Fix(fmt.Errorf("xcrun simctl doesn't work: %s", firstLine(string(o))), URLXcode,
			"the developer tools point at the Command Line Tools, not Xcode:",
			"  sudo xcode-select -s /Applications/Xcode.app/Contents/Developer",
			"then open Xcode once, to let it install its components")
	}
	return nil
}

// simctlList is `xcrun simctl list --json`.
type simctlList struct {
	DeviceTypes []simModel `json:"devicetypes"`
	Runtimes    []struct {
		Name, Identifier, Version, Platform string
		IsAvailable                         bool
		SupportedDeviceTypes                []simModel
	} `json:"runtimes"`
	Devices map[string][]struct {
		Name, UDID, State, DeviceTypeIdentifier string
		IsAvailable                             bool
		DataPathSize, LogPathSize               int64
		LastUsedAt                              time.Time
	} `json:"devices"`
}

type simModel struct{ Name, Identifier, ProductFamily string }

// isIOS: an iOS runtime (not watchOS, tvOS, visionOS).
func isIOS(platform, id string) bool {
	return platform == "iOS" || platform == "" && strings.Contains(id, "SimRuntime.iOS-")
}

// parseSimctl reads simctl's list: the iOS runtimes, newest first, and
// the devices on them.
func parseSimctl(raw []byte) ([]Runtime, []Device, error) {
	var l simctlList
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, nil, fmt.Errorf("reading `xcrun simctl list --json`: %w", err)
	}
	models := map[string]string{}
	for _, t := range l.DeviceTypes {
		models[t.Identifier] = t.Name
	}
	var rts []Runtime
	version := map[string]string{}
	for _, r := range l.Runtimes {
		if !isIOS(r.Platform, r.Identifier) || !r.IsAvailable {
			continue
		}
		rt := Runtime{Platform: IOS, Version: r.Version, Name: r.Name, ID: r.Identifier}
		for _, t := range r.SupportedDeviceTypes {
			rt.Models = append(rt.Models, Model{Name: t.Name, ID: t.Identifier})
		}
		rts = append(rts, rt)
		version[r.Identifier] = r.Version
	}
	slices.SortStableFunc(rts, func(a, b Runtime) int { return newestFirst(a.Version, b.Version) })
	var devs []Device
	for rid, list := range l.Devices {
		v, ok := version[rid]
		if !ok {
			continue
		}
		for _, d := range list {
			if !d.IsAvailable {
				continue
			}
			model := models[d.DeviceTypeIdentifier]
			if model == "" {
				model = strings.ReplaceAll(d.DeviceTypeIdentifier[strings.LastIndex(d.DeviceTypeIdentifier, ".")+1:], "-", " ")
			}
			devs = append(devs, Device{Platform: IOS, Name: d.Name, ID: d.UDID, OS: v, Model: model, Running: d.State == "Booted",
				Runtime: rid, Size: d.DataPathSize + d.LogPathSize, LastUsed: d.LastUsedAt})
		}
	}
	slices.SortStableFunc(devs, func(a, b Device) int {
		if c := newestFirst(a.OS, b.OS); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return rts, devs, nil
}

// IOSList is the iOS runtimes installed, newest first, and the simulators.
func IOSList() ([]Runtime, []Device, error) {
	if err := IOSReady(); err != nil {
		return nil, nil, err
	}
	raw, err := exec.Command("xcrun", "simctl", "list", "--json").Output()
	if err != nil {
		return nil, nil, fmt.Errorf("xcrun simctl list: %w", err)
	}
	return parseSimctl(raw)
}

var reBareIPhone = regexp.MustCompile(`^iPhone \d+$`)

// defaultIOSModel is the newest plain iPhone ("iPhone 17") the runtime
// supports, else its first iPhone.
func defaultIOSModel(models []Model) (Model, bool) {
	for _, m := range models {
		if reBareIPhone.MatchString(m.Name) {
			return m, true
		}
	}
	for _, m := range models {
		if strings.HasPrefix(m.Name, "iPhone") {
			return m, true
		}
	}
	return Model{}, false
}

// PickRuntime is the newest runtime matching version (all when empty);
// when none is installed, the error says how to get it.
func PickRuntime(rts []Runtime, platform, version string) (Runtime, error) {
	for _, r := range rts {
		if r.Platform == platform && matchVersion(version, r.Version) {
			return r, nil
		}
	}
	what := "no " + platform + " version"
	if version != "" {
		what = fmt.Sprintf("%s %s is not", map[string]string{IOS: "iOS", Android: "Android"}[platform], version)
	}
	url := URLRuntimes
	if platform == Android {
		url = URLSDKManager
	}
	return Runtime{}, out.Fix(fmt.Errorf("%s installed for %ss", what, map[string]string{IOS: "simulator", Android: "emulator"}[platform]), url,
		fmt.Sprintf("relix devices download %s%s   (a few GB)", platform, flagIf("--os", version)))
}

func flagIf(flag, v string) string {
	if v == "" {
		return ""
	}
	return " " + flag + " " + v
}

// CreateIOS makes a simulator: the newest iOS matching version, the
// model named (the newest plain iPhone when empty), called name (the
// model and the version when empty).
func CreateIOS(l *out.Logger, rts []Runtime, version, model, name string) (Device, error) {
	rt, err := PickRuntime(rts, IOS, version)
	if err != nil {
		return Device{}, err
	}
	m, ok := defaultIOSModel(rt.Models)
	if model != "" {
		m, ok = pickModel(rt.Models, model)
	}
	if !ok {
		return Device{}, out.Fix(fmt.Errorf("%s has no device %q", rt.Name, model), "", "`relix devices models ios` lists them")
	}
	if name == "" {
		name = fmt.Sprintf("%s (%s)", m.Name, rt.Name)
	}
	o, err := l.Output("", nil, "xcrun", "simctl", "create", name, m.ID, rt.ID)
	if err != nil {
		return Device{}, fmt.Errorf("xcrun simctl create: %s", strings.TrimSpace(o))
	}
	return Device{Platform: IOS, Name: name, ID: lastLine(o), OS: rt.Version, Model: m.Name}, nil
}

// BootIOS boots the simulator and waits until it is ready; show opens it
// in the Simulator app.
func BootIOS(l *out.Logger, d Device, show bool) error {
	if !d.Running {
		if o, err := l.Output("", nil, "xcrun", "simctl", "boot", d.ID); err != nil && !strings.Contains(o, "Booted") {
			return fmt.Errorf("xcrun simctl boot: %s", strings.TrimSpace(o))
		}
	}
	if show {
		l.Output("", nil, "open", "-a", "Simulator", "--args", "-CurrentDeviceUDID", d.ID)
	}
	if o, err := l.Output("", nil, "xcrun", "simctl", "bootstatus", d.ID, "-b"); err != nil {
		return fmt.Errorf("xcrun simctl bootstatus: %s", lastLine(o))
	}
	return nil
}

// ShutdownIOS shuts the simulator down.
func ShutdownIOS(l *out.Logger, d Device) error {
	if o, err := l.Output("", nil, "xcrun", "simctl", "shutdown", d.ID); err != nil && !strings.Contains(o, "Shutdown") {
		return fmt.Errorf("xcrun simctl shutdown: %s", strings.TrimSpace(o))
	}
	return nil
}

// DeleteIOS deletes the simulator, its apps and data.
func DeleteIOS(l *out.Logger, d Device) error {
	if o, err := l.Output("", nil, "xcrun", "simctl", "delete", d.ID); err != nil {
		return fmt.Errorf("xcrun simctl delete: %s", strings.TrimSpace(o))
	}
	return nil
}

// DownloadIOS downloads an iOS version for simulators (the newest when
// version is empty), through Xcode.
func DownloadIOS(l *out.Logger, version string) error {
	args := []string{"-downloadPlatform", "iOS"}
	if version != "" {
		args = append(args, "-buildVersion", version)
	}
	all := func(string) bool { return true }
	if err := l.Run("download-ios", "", nil, all, "xcodebuild", args...); err != nil {
		return out.Fix(err, URLRuntimes, "or Xcode > Settings > Components, the + under the list")
	}
	return nil
}

// InstallIOS installs the .app on the booted simulator.
func InstallIOS(l *out.Logger, d Device, app string) error {
	if o, err := l.Output("", nil, "xcrun", "simctl", "install", d.ID, app); err != nil {
		return fmt.Errorf("xcrun simctl install: %s", strings.TrimSpace(o))
	}
	return nil
}

// LaunchIOS starts the app, stopping a copy already running. With
// console, the app's output follows on the terminal until it quits or
// Ctrl-C.
func LaunchIOS(l *out.Logger, d Device, bundleID string, console bool) error {
	args := []string{"simctl", "launch", "--terminate-running-process"}
	if console {
		args = append(args, "--console-pty")
	}
	args = append(args, d.ID, bundleID)
	if console {
		l.Info("the app's output follows; Ctrl-C stops following (the app keeps running)")
		c := exec.Command("xcrun", args...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return followed(c.Run())
	}
	if o, err := l.Output("", nil, "xcrun", args...); err != nil {
		return fmt.Errorf("xcrun simctl launch: %s", strings.TrimSpace(o))
	}
	return nil
}

// followed is the end of following an app's output: stopped by Ctrl-C
// (or another signal) is how it is meant to end.
func followed(err error) error {
	var e *exec.ExitError
	if errors.As(err, &e) {
		if ws, ok := e.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return nil
		}
	}
	return err
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndex(s, "\n")+1:]
}
