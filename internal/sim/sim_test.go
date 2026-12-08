package sim

import (
	"os"
	"path/filepath"
	"testing"
)

const simctlJSON = `{
 "devicetypes": [
  {"name": "iPhone 17 Pro", "identifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-17-Pro", "productFamily": "iPhone"},
  {"name": "iPhone 17", "identifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-17", "productFamily": "iPhone"}
 ],
 "runtimes": [
  {"name": "iOS 18.2", "identifier": "com.apple.CoreSimulator.SimRuntime.iOS-18-2", "version": "18.2", "platform": "iOS", "isAvailable": true,
   "supportedDeviceTypes": [{"name": "iPhone 16 Pro", "identifier": "t.iPhone-16-Pro"}, {"name": "iPhone 16", "identifier": "t.iPhone-16"}]},
  {"name": "iOS 26.5", "identifier": "com.apple.CoreSimulator.SimRuntime.iOS-26-5", "version": "26.5", "platform": "iOS", "isAvailable": true,
   "supportedDeviceTypes": [{"name": "iPhone 17 Pro", "identifier": "t.iPhone-17-Pro"}, {"name": "iPhone 17e", "identifier": "t.iPhone-17e"}, {"name": "iPhone 17", "identifier": "t.iPhone-17"}]},
  {"name": "watchOS 11.0", "identifier": "com.apple.CoreSimulator.SimRuntime.watchOS-11-0", "version": "11.0", "platform": "watchOS", "isAvailable": true}
 ],
 "devices": {
  "com.apple.CoreSimulator.SimRuntime.iOS-26-5": [
   {"name": "iPhone 17 Pro", "udid": "AAA", "state": "Booted", "deviceTypeIdentifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-17-Pro", "isAvailable": true},
   {"name": "iPhone 17", "udid": "BBB", "state": "Shutdown", "deviceTypeIdentifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-17", "isAvailable": true}
  ],
  "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
   {"name": "iPhone 17", "udid": "CCC", "state": "Shutdown", "deviceTypeIdentifier": "t.iPhone-16", "isAvailable": true},
   {"name": "Broken", "udid": "DDD", "state": "Shutdown", "isAvailable": false}
  ],
  "com.apple.CoreSimulator.SimRuntime.watchOS-11-0": [
   {"name": "Watch", "udid": "EEE", "state": "Shutdown", "isAvailable": true}
  ]
 }
}`

func TestParseSimctl(t *testing.T) {
	rts, devs, err := parseSimctl([]byte(simctlJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(rts) != 2 || rts[0].Version != "26.5" {
		t.Fatalf("runtimes: %+v", rts)
	}
	if len(devs) != 3 || devs[0].OS != "26.5" || devs[1].ID != "AAA" || !devs[1].Running || devs[2].OS != "18.2" {
		t.Fatalf("devices: %+v", devs)
	}
	if m, _ := defaultIOSModel(rts[0].Models); m.Name != "iPhone 17" {
		t.Errorf("default model %q, want the plain iPhone 17", m.Name)
	}
	if m, _ := pickModel(rts[0].Models, "17 pro"); m.Name != "iPhone 17 Pro" {
		t.Errorf("pickModel: %q", m.Name)
	}

	// Choosing: a running one first; the version as a prefix; a name two
	// devices share needs an ID.
	if d, ok, _ := Choose(devs, IOS, "", "", ""); !ok || d.ID != "AAA" {
		t.Errorf("default: %+v", d)
	}
	if d, ok, _ := Choose(devs, IOS, "", "18", ""); !ok || d.ID != "CCC" {
		t.Errorf("--os 18: %+v", d)
	}
	if _, ok, _ := Choose(devs, IOS, "", "17", ""); ok {
		t.Error("--os 17 matched")
	}
	if _, _, err := Choose(devs, IOS, "iPhone 17", "", ""); err == nil {
		t.Error("an ambiguous name was taken")
	}
	if d, _, err := Choose(devs, IOS, "CCC", "", ""); err != nil || d.Name != "iPhone 17" {
		t.Errorf("by ID: %+v %v", d, err)
	}
	if _, err := PickRuntime(rts, IOS, "17"); err == nil {
		t.Error("iOS 17 isn't installed")
	}
}

func TestAndroidVersions(t *testing.T) {
	for in, want := range map[string]int{"15": 35, "35": 35, "api-35": 35, "API35": 35, "16": 36, "17": 37, "12L": 32, "12": 31, "8.1": 27, "8": 27, "9": 28, "21": 21} {
		if got, err := AndroidAPI(in); err != nil || got != want {
			t.Errorf("AndroidAPI(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"4.4", "x", ""} {
		if _, err := AndroidAPI(bad); err == nil {
			t.Errorf("AndroidAPI(%q) should fail", bad)
		}
	}
	if v := AndroidVersion(35); v != "15" {
		t.Errorf("AndroidVersion(35) = %q", v)
	}
	if v, _ := NormalizeOS(Android, "35"); v != "15" {
		t.Errorf("NormalizeOS: %q", v)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidFiles(t *testing.T) {
	sdk := t.TempDir()
	for _, img := range []string{"android-34/google_apis", "android-35/google_apis", "android-35/google_apis_playstore", "android-Baklava/google_apis"} {
		write(t, filepath.Join(sdk, "system-images", img, "arm64-v8a", "source.properties"), "")
	}
	write(t, filepath.Join(sdk, "system-images", "android-33/default/x86_64/source.properties"), "")
	rts := readImages(sdk, "arm64-v8a")
	if len(rts) != 3 || rts[0].Tag != "google_apis_playstore" || rts[0].ID != "system-images;android-35;google_apis_playstore;arm64-v8a" || rts[2].API != 34 {
		t.Fatalf("images: %+v", rts)
	}

	home := t.TempDir()
	write(t, filepath.Join(home, "Pixel_8_API_35.ini"), "path="+filepath.Join(home, "Pixel_8_API_35.avd")+"\n")
	write(t, filepath.Join(home, "Pixel_8_API_35.avd", "config.ini"), "hw.device.name = pixel_8\nimage.sysdir.1 = system-images/android-35/google_apis_playstore/arm64-v8a/\n")
	write(t, filepath.Join(home, "moved.ini"), "path=/nowhere\n")
	write(t, filepath.Join(home, "moved.avd", "config.ini"), "hw.device.name=pixel_6\nimage.sysdir.1=system-images/android-30/google_apis/arm64-v8a/\n")
	devs := readAVDs(home)
	if len(devs) != 2 || devs[0].Name != "Pixel_8_API_35" || devs[0].OS != "15" || devs[0].Model != "pixel_8" || devs[1].OS != "11" {
		t.Fatalf("AVDs: %+v", devs)
	}

	models := []Model{{"Nexus 5", "Nexus 5"}, {"pixel_7", "pixel_7"}, {"pixel_9", "pixel_9"}, {"pixel_9_pro", "pixel_9_pro"}, {"pixel_10", "pixel_10"}}
	if m, _ := defaultAndroidModel(models); m.ID != "pixel_10" {
		t.Errorf("default model %q", m.ID)
	}
	if m, _ := pickModel(models, "Pixel 9 Pro"); m.ID != "pixel_9_pro" {
		t.Errorf("pickModel: %q", m.ID)
	}
}

// What this computer has, read only: nothing is made or started.
func TestThisComputer(t *testing.T) {
	if IOSReady() == nil {
		rts, devs, err := IOSList()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("iOS: %d runtimes, %d simulators", len(rts), len(devs))
	}
	if tools, err := AndroidReady(); err == nil {
		rts, devs := AndroidList(tools)
		t.Logf("Android: %d images, %d emulators", len(rts), len(devs))
	}
}
