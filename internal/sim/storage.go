package sim

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"ella.to/relix/internal/out"
)

// Image is an OS version installed to make devices with, and what it
// takes on disk.
type Image struct {
	Runtime
	Size      int64
	LastUsed  time.Time // iOS; zero when unknown
	Deletable bool      // false for an iOS that comes inside Xcode
	Users     int       // devices made with it
	deleteID  string    // iOS: the disk image's identifier; Android: the SDK package
}

// Storage is what one platform's devices take on disk.
type Storage struct {
	Platform string
	Devices  []Device // biggest first, with Size and LastUsed
	Broken   []Device // iOS: devices whose iOS isn't installed any more
	Images   []Image  // biggest first
}

// Total is everything Storage counted.
func (s Storage) Total() int64 {
	var n int64
	for _, d := range slices.Concat(s.Devices, s.Broken) {
		n += d.Size
	}
	for _, i := range s.Images {
		n += i.Size
	}
	return n
}

// IOSStorage measures the simulators (simctl's own sizes and last use)
// and the iOS versions installed as disk images.
func IOSStorage() (Storage, error) {
	s := Storage{Platform: IOS}
	if err := IOSReady(); err != nil {
		return s, err
	}
	raw, err := exec.Command("xcrun", "simctl", "list", "--json").Output()
	if err != nil {
		return s, fmt.Errorf("xcrun simctl list: %w", err)
	}
	_, devs, err := parseSimctl(raw)
	if err != nil {
		return s, err
	}
	s.Devices, s.Broken = devs, brokenIOS(raw)
	if img, err := exec.Command("xcrun", "simctl", "runtime", "list", "--json").Output(); err == nil {
		s.Images = iosImages(img, devs)
	}
	sortBySize(&s)
	return s, nil
}

// brokenIOS are the simulators simctl marks unavailable: their runtime
// was deleted, or never came with this Xcode.
func brokenIOS(raw []byte) []Device {
	var l simctlList
	json.Unmarshal(raw, &l)
	var out []Device
	for rid, list := range l.Devices {
		for _, d := range list {
			if d.IsAvailable {
				continue
			}
			osName := strings.ReplaceAll(rid[strings.LastIndex(rid, ".")+1:], "-", " ")
			out = append(out, Device{Platform: IOS, Name: d.Name, ID: d.UDID, OS: osName, Runtime: rid, Size: d.DataPathSize + d.LogPathSize, LastUsed: d.LastUsedAt})
		}
	}
	return out
}

// iosImages reads `xcrun simctl runtime list --json`: the iOS versions
// installed as disk images, which simctl can delete.
func iosImages(raw []byte, devs []Device) []Image {
	var list map[string]struct {
		Identifier, RuntimeIdentifier, Version, PlatformIdentifier, State string
		SizeBytes                                                         int64
		Deletable                                                         bool
		LastUsedAt                                                        time.Time
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []Image
	for _, r := range list {
		if !strings.Contains(r.PlatformIdentifier, "iphonesimulator") {
			continue
		}
		img := Image{
			Runtime:  Runtime{Platform: IOS, Version: r.Version, Name: "iOS " + r.Version, ID: r.RuntimeIdentifier},
			Size:     r.SizeBytes,
			LastUsed: r.LastUsedAt, Deletable: r.Deletable, deleteID: r.Identifier,
		}
		for _, d := range devs {
			if d.Runtime == r.RuntimeIdentifier {
				img.Users++
			}
		}
		out = append(out, img)
	}
	return out
}

// AndroidStorage measures the emulators' folders (what they really take:
// their disks are sparse) and every system image in the SDK.
func AndroidStorage(t AndroidTools) Storage {
	_, devs := AndroidList(t)
	for i, d := range devs {
		devs[i].Size = diskUsage(d.dir)
		switch {
		case d.Running:
			devs[i].LastUsed = time.Now()
		case !fileExists(filepath.Join(d.dir, "hardware-qemu.ini")):
			// never booted: avdmanager writes only config.ini, the
			// emulator the rest on its first boot
			devs[i].LastUsed = time.Time{}
		default:
			devs[i].LastUsed = lastModified(d.dir)
		}
	}
	s := Storage{Platform: Android, Devices: devs}
	abis := map[string]bool{}
	for _, dir := range globDirs(filepath.Join(t.SDK, "system-images", "*", "*", "*")) {
		abis[filepath.Base(dir)] = true
	}
	for abi := range abis {
		for _, rt := range readImages(t.SDK, abi) {
			parts := strings.Split(rt.ID, ";")
			img := Image{Runtime: rt, Deletable: true, deleteID: rt.ID,
				Size: diskUsage(filepath.Join(t.SDK, filepath.Join(parts...)))}
			if abi != HostABI() {
				img.Name += ", " + abi
			}
			for _, d := range devs {
				if d.Image == rt.ID {
					img.Users++
				}
			}
			s.Images = append(s.Images, img)
		}
	}
	sortBySize(&s)
	return s
}

func sortBySize(s *Storage) {
	slices.SortStableFunc(s.Devices, func(a, b Device) int { return cmp.Compare(b.Size, a.Size) })
	slices.SortStableFunc(s.Images, func(a, b Image) int { return cmp.Compare(b.Size, a.Size) })
}

// diskUsage is what dir takes on disk: allocated blocks, so a sparse
// emulator disk counts for what it holds, not its nominal size.
func diskUsage(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				n += st.Blocks * 512
			} else {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// lastModified is the newest file directly in dir: when an emulator last
// ran (it rewrites its launch files and disks), or was made.
func lastModified(dir string) time.Time {
	var t time.Time
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	}
	return t
}

// Plan is what a prune deletes.
type Plan struct {
	Devices []Device
	Broken  []Device
	Images  []Image
}

// Frees is the space the plan gives back.
func (p Plan) Frees() int64 {
	return Storage{Devices: p.Devices, Broken: p.Broken, Images: p.Images}.Total()
}

// Empty reports whether there is nothing to delete.
func (p Plan) Empty() bool { return len(p.Devices)+len(p.Broken)+len(p.Images) == 0 }

// PlanPrune picks what to delete: devices not running and not used since
// cutoff (never used counts as unused), iOS devices whose iOS is gone,
// and with images, the OS versions no device left uses.
func PlanPrune(s Storage, cutoff time.Time, images bool) Plan {
	p := Plan{Broken: s.Broken}
	kept := map[string]int{}
	for _, d := range s.Devices {
		if !d.Running && d.LastUsed.Before(cutoff) {
			p.Devices = append(p.Devices, d)
			continue
		}
		kept[d.Runtime+d.Image]++
	}
	if images {
		for _, img := range s.Images {
			if img.Deletable && kept[img.ID] == 0 {
				p.Images = append(p.Images, img)
			}
		}
	}
	return p
}

// DeleteBrokenIOS deletes every simulator whose iOS isn't installed.
func DeleteBrokenIOS(l *out.Logger) error {
	if o, err := l.Output("", nil, "xcrun", "simctl", "delete", "unavailable"); err != nil {
		return fmt.Errorf("xcrun simctl delete unavailable: %s", strings.TrimSpace(o))
	}
	return nil
}

// DeleteImage uninstalls an OS version: simctl deletes an iOS disk image,
// sdkmanager a system image.
func DeleteImage(l *out.Logger, t AndroidTools, img Image) error {
	if !img.Deletable {
		return fmt.Errorf("%s comes inside Xcode: it goes with Xcode", img.Name)
	}
	if img.Platform == IOS {
		if o, err := l.Output("", nil, "xcrun", "simctl", "runtime", "delete", img.deleteID); err != nil {
			return fmt.Errorf("xcrun simctl runtime delete: %s", strings.TrimSpace(o))
		}
		return nil
	}
	if t.SDKManager == "" {
		return out.Fix(fmt.Errorf("sdkmanager is not installed, which uninstalls %s", img.ID), URLSDKManager,
			"Android Studio > Settings > Android SDK > SDK Tools: tick Android SDK Command-line Tools")
	}
	if o, err := command(l, t.env(), "", t.SDKManager, "--uninstall", img.deleteID); err != nil {
		return fmt.Errorf("sdkmanager --uninstall: %s", lastLine(o))
	}
	return nil
}
