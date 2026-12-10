// Package sim runs apps on iOS simulators and Android emulators: the
// devices (listed, made for an OS version, booted, shut down, deleted),
// the OS versions installed to make them with, and the tools behind them.
//
//	iOS      xcrun simctl, from Xcode; OS versions with xcodebuild -downloadPlatform
//	Android  the SDK's emulator, adb, avdmanager and sdkmanager
//
// Listing changes nothing and needs no project.
package sim

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Platforms, as the command line names them.
const (
	IOS     = "ios"
	Android = "android"
)

// Device is a simulator (iOS) or an emulator (Android).
type Device struct {
	Platform string
	Name     string
	ID       string // the UDID; the AVD's name
	OS       string // "26.5"; "15"
	API      int    // Android's API level
	Model    string // "iPhone 17"; "pixel_8"
	Running  bool
	Serial   string // Android, running: emulator-5554
	Image    string // Android: system-images;android-35;google_apis;arm64-v8a
	Runtime  string // iOS: the runtime it runs, com.apple.CoreSimulator.SimRuntime.iOS-26-5

	// Size is its apps and data on disk, LastUsed when it last ran (zero
	// when never), as Storage measures them.
	Size     int64
	LastUsed time.Time
	dir      string // Android: the AVD's folder
}

func (d Device) String() string {
	if d.Platform == IOS {
		if strings.Contains(d.Name, "iOS "+d.OS) {
			return fmt.Sprintf("%s (%s)", d.Name, d.ID)
		}
		return fmt.Sprintf("%s (iOS %s, %s)", d.Name, d.OS, d.ID)
	}
	return fmt.Sprintf("%s (Android %s, API %d)", d.Name, d.OS, d.API)
}

// Runtime is an OS version installed to make devices with.
type Runtime struct {
	Platform string
	Version  string // "26.5"; "15"
	API      int    // Android
	Name     string // "iOS 26.5"; "Android 15 (API 35), google_apis"
	ID       string // simctl's runtime identifier; the SDK package
	Tag      string // Android: google_apis_playstore, google_apis, default
	Models   []Model
}

// Model is a kind of device: an iPhone, a Pixel.
type Model struct {
	Name, ID string
}

// matchVersion: an asked-for version matches it whole or as a prefix
// ("18" matches 18.2); empty matches all.
func matchVersion(asked, have string) bool {
	return asked == "" || have == asked || strings.HasPrefix(have, asked+".")
}

// newestFirst sorts versions as numbers: 26.5 before 18.2 before 9.
func newestFirst(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return cmp.Compare(y, x)
		}
	}
	return 0
}

// pickModel is the model named name: exactly, else the shortest whose
// name contains it, ignoring case and spaces vs underscores.
func pickModel(models []Model, name string) (Model, bool) {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", " ")) }
	n := norm(name)
	for _, m := range models {
		if norm(m.Name) == n || norm(m.ID) == n {
			return m, true
		}
	}
	var found []Model
	for _, m := range models {
		if strings.Contains(norm(m.Name), n) {
			found = append(found, m)
		}
	}
	if len(found) == 0 {
		return Model{}, false
	}
	return slices.MinFunc(found, func(a, b Model) int { return cmp.Compare(len(a.Name), len(b.Name)) }), true
}

// Choose is the device to run on: the one named, else one matching os and
// model, running ones first. ok is false when none matches.
func Choose(devices []Device, platform, name, os, model string) (Device, bool, error) {
	if name != "" {
		d, err := Find(devices, name)
		if err != nil {
			return Device{}, false, err
		}
		if d.Platform != platform {
			return Device{}, false, fmt.Errorf("%s is an %s device, not %s", d.Name, d.Platform, platform)
		}
		return d, true, nil
	}
	var fit []Device
	for _, d := range devices {
		if d.Platform != platform || !matchVersion(os, d.OS) {
			continue
		}
		if model != "" {
			if _, ok := pickModel([]Model{{Name: d.Model}}, model); !ok {
				continue
			}
		}
		fit = append(fit, d)
	}
	if len(fit) == 0 {
		return Device{}, false, nil
	}
	slices.SortStableFunc(fit, func(a, b Device) int {
		if a.Running != b.Running {
			if a.Running {
				return -1
			}
			return 1
		}
		return newestFirst(a.OS, b.OS)
	})
	return fit[0], true, nil
}

// Find is the device whose name or ID is name; a name two iOS devices
// share is refused, with their IDs.
func Find(devices []Device, name string) (Device, error) {
	var found []Device
	for _, d := range devices {
		if d.ID == name || strings.EqualFold(d.Name, name) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return Device{}, fmt.Errorf("no device %q: `relix devices` lists them", name)
	}
	var ids []string
	for _, d := range found {
		ids = append(ids, d.ID+" (iOS "+d.OS+")")
	}
	return Device{}, fmt.Errorf("%d devices are named %q; give one's ID: %s", len(found), name, strings.Join(ids, ", "))
}

var reSafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
