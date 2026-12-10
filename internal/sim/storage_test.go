package sim

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIOSStorageParsing(t *testing.T) {
	raw := []byte(`{"devices": {
	  "com.apple.CoreSimulator.SimRuntime.iOS-26-5": [
	    {"name": "Big", "udid": "A", "state": "Booted", "isAvailable": true, "dataPathSize": 4000, "logPathSize": 10, "lastUsedAt": "2026-12-07T17:14:12Z"},
	    {"name": "Fresh", "udid": "B", "state": "Shutdown", "isAvailable": true, "dataPathSize": 18}
	  ],
	  "com.apple.CoreSimulator.SimRuntime.iOS-17-5": [
	    {"name": "Orphan", "udid": "C", "state": "Shutdown", "isAvailable": false, "dataPathSize": 900}
	  ]},
	 "runtimes": [{"name": "iOS 26.5", "identifier": "com.apple.CoreSimulator.SimRuntime.iOS-26-5", "version": "26.5", "platform": "iOS", "isAvailable": true}]}`)
	_, devs, err := parseSimctl(raw)
	if err != nil || len(devs) != 2 {
		t.Fatalf("%v %+v", err, devs)
	}
	if devs[0].Size != 4010 || devs[0].LastUsed.IsZero() || devs[0].Runtime != "com.apple.CoreSimulator.SimRuntime.iOS-26-5" || !devs[1].LastUsed.IsZero() {
		t.Fatalf("%+v", devs)
	}
	broken := brokenIOS(raw)
	if len(broken) != 1 || broken[0].ID != "C" || broken[0].OS != "iOS 17 5" || broken[0].Size != 900 {
		t.Fatalf("broken: %+v", broken)
	}

	imgs := iosImages([]byte(`{
	  "X": {"identifier": "X", "runtimeIdentifier": "com.apple.CoreSimulator.SimRuntime.iOS-26-5", "version": "26.5",
	        "platformIdentifier": "com.apple.platform.iphonesimulator", "sizeBytes": 8494282293, "deletable": true, "lastUsedAt": "2026-12-09T17:41:55Z"},
	  "Y": {"identifier": "Y", "runtimeIdentifier": "com.apple.CoreSimulator.SimRuntime.watchOS-11-0", "version": "11.0",
	        "platformIdentifier": "com.apple.platform.watchsimulator", "sizeBytes": 5, "deletable": true}}`), devs)
	if len(imgs) != 1 || imgs[0].Users != 2 || imgs[0].Size != 8494282293 || imgs[0].deleteID != "X" || imgs[0].Name != "iOS 26.5" {
		t.Fatalf("images: %+v", imgs)
	}
}

// A prune never takes a running device, or an image a kept device uses.
func TestPlanPrune(t *testing.T) {
	now := time.Now()
	old, recent := now.AddDate(0, -3, 0), now.AddDate(0, 0, -2)
	s := Storage{
		Platform: Android,
		Devices: []Device{
			{Name: "running-old", Running: true, LastUsed: old, Image: "img35", Size: 10},
			{Name: "old", LastUsed: old, Image: "img34", Size: 100},
			{Name: "never", Image: "img34", Size: 1},
			{Name: "recent", LastUsed: recent, Image: "img33", Size: 50},
		},
		Images: []Image{
			{Runtime: Runtime{ID: "img35"}, Deletable: true, Size: 1000},
			{Runtime: Runtime{ID: "img34"}, Deletable: true, Size: 2000},
			{Runtime: Runtime{ID: "img33"}, Deletable: true, Size: 3000},
			{Runtime: Runtime{ID: "img30"}, Deletable: true, Size: 4000},
			{Runtime: Runtime{ID: "xcode"}, Deletable: false, Size: 5000},
		},
	}
	p := PlanPrune(s, now.AddDate(0, 0, -30), false)
	if len(p.Devices) != 2 || p.Devices[0].Name != "old" || p.Devices[1].Name != "never" || len(p.Images) != 0 || p.Frees() != 101 {
		t.Fatalf("devices only: %+v", p)
	}
	p = PlanPrune(s, now.AddDate(0, 0, -30), true)
	var ids []string
	for _, i := range p.Images {
		ids = append(ids, i.ID)
	}
	if len(ids) != 2 || ids[0] != "img34" || ids[1] != "img30" || p.Frees() != 101+2000+4000 {
		t.Fatalf("with images: %v, frees %d", ids, p.Frees())
	}
	// nothing was used before that, but a device never used still counts
	if p := PlanPrune(s, old.AddDate(0, 0, -1), false); len(p.Devices) != 1 || p.Devices[0].Name != "never" {
		t.Fatalf("only the never-used device: %+v", p)
	}
}

func TestDiskUsage(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 10000), 0o644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "b"), make([]byte, 5000), 0o644)
	if n := diskUsage(dir); n < 15000 || n > 64*1024 {
		t.Errorf("diskUsage %d", n)
	}
	// a sparse file counts for what it holds
	f, _ := os.Create(filepath.Join(dir, "sparse"))
	f.Truncate(1 << 30)
	f.Close()
	if n := diskUsage(dir); n > 1<<20 {
		t.Errorf("a 1 GiB sparse file counted as %d bytes", n)
	}
	if lastModified(dir).IsZero() {
		t.Error("lastModified")
	}
}

// What this computer's devices take, read only.
func TestThisComputerStorage(t *testing.T) {
	if s, err := IOSStorage(); err == nil {
		t.Logf("iOS: %d devices, %d broken, %d images, %.1f GB", len(s.Devices), len(s.Broken), len(s.Images), float64(s.Total())/1e9)
	}
	if tools, err := AndroidReady(); err == nil {
		s := AndroidStorage(tools)
		t.Logf("Android: %d devices, %d images, %.1f GB", len(s.Devices), len(s.Images), float64(s.Total())/1e9)
	}
}

// An AVD never booted holds only config.ini: it counts as never used.
func TestAndroidNeverBooted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", home)
	for _, name := range []string{"fresh", "used"} {
		dir := filepath.Join(home, name+".avd")
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(home, name+".ini"), []byte("path="+dir+"\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "config.ini"), []byte("hw.device.name=pixel_7\n"), 0o644)
	}
	os.WriteFile(filepath.Join(home, "used.avd", "hardware-qemu.ini"), nil, 0o644)
	s := AndroidStorage(AndroidTools{SDK: t.TempDir()})
	used := map[string]bool{}
	for _, d := range s.Devices {
		used[d.Name] = !d.LastUsed.IsZero()
	}
	if used["fresh"] || !used["used"] {
		t.Fatalf("last used: %v", used)
	}
}
