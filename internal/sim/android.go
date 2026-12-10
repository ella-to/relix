package sim

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ella.to/relix/internal/gradle"
	"ella.to/relix/internal/out"
)

// The pages to fix Android emulators with.
const (
	URLAndroidStudio = "https://developer.android.com/studio"
	URLSDKManager    = "https://developer.android.com/studio/intro/update#sdk-manager"
	URLEmulator      = "https://developer.android.com/studio/run/emulator"
)

// AndroidTools are the SDK's programs emulators need.
type AndroidTools struct {
	SDK, Java                             string
	Emulator, ADB, AVDManager, SDKManager string
}

func (t AndroidTools) env() []string { return []string{"JAVA_HOME=" + t.Java, "ANDROID_HOME=" + t.SDK} }

// AndroidReady finds the SDK's tools; the error says how to install
// what's missing.
func AndroidReady() (AndroidTools, error) {
	t := AndroidTools{SDK: gradle.SDK()}
	if t.SDK == "" {
		return t, out.Fix(errors.New("no Android SDK found"), URLAndroidStudio, "install Android Studio and open it once, or set ANDROID_HOME")
	}
	t.Java, _ = gradle.JavaHome()
	t.Emulator = exe(filepath.Join(t.SDK, "emulator", "emulator"))
	t.ADB = exe(filepath.Join(t.SDK, "platform-tools", "adb"))
	for _, dir := range append([]string{filepath.Join(t.SDK, "cmdline-tools", "latest", "bin")}, globDirs(filepath.Join(t.SDK, "cmdline-tools", "*", "bin"))...) {
		if t.AVDManager == "" {
			t.AVDManager = exe(filepath.Join(dir, "avdmanager"))
			t.SDKManager = exe(filepath.Join(dir, "sdkmanager"))
		}
	}
	var missing, packages []string
	if t.Emulator == "" {
		missing, packages = append(missing, "Android Emulator"), append(packages, "emulator")
	}
	if t.ADB == "" {
		missing, packages = append(missing, "Android SDK Platform-Tools"), append(packages, "platform-tools")
	}
	if t.AVDManager == "" {
		missing, packages = append(missing, "Android SDK Command-line Tools"), append(packages, "cmdline-tools;latest")
	}
	if len(missing) > 0 {
		do := []string{"Android Studio > Settings > Languages & Frameworks > Android SDK > SDK Tools: tick " + strings.Join(missing, ", ")}
		if t.SDKManager != "" {
			do = append(do, "or: sdkmanager "+strings.Join(out.QuoteAll(packages), " "))
		}
		return t, out.Fix(fmt.Errorf("the SDK at %s lacks %s", t.SDK, strings.Join(missing, ", ")), URLSDKManager, do...)
	}
	if t.Java == "" {
		return t, out.Fix(errors.New("no JDK found, which avdmanager needs"), URLAndroidStudio, "install Android Studio (it brings one), or set JAVA_HOME")
	}
	return t, nil
}

func exe(p string) string {
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
		return p
	}
	return ""
}

func globDirs(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	return m
}

// HostABI is the system images' ABI this computer emulates fast.
func HostABI() string {
	if runtime.GOARCH == "arm64" {
		return "arm64-v8a"
	}
	return "x86_64"
}

// Android versions before 13 by API level; from 13 (API 33) on, the API
// level is the version + 20.
var oldAndroid = map[int]string{21: "5.0", 22: "5.1", 23: "6.0", 24: "7.0", 25: "7.1", 26: "8.0", 27: "8.1", 28: "9", 29: "10", 30: "11", 31: "12", 32: "12L"}

// AndroidVersion is the Android version of an API level: 35 is "15".
func AndroidVersion(api int) string {
	if v, ok := oldAndroid[api]; ok {
		return v
	}
	if api >= 33 {
		return strconv.Itoa(api - 20)
	}
	return "API " + strconv.Itoa(api)
}

// AndroidAPI reads an Android version or API level: "15", "35",
// "api-35", "12L", "8.1". A number from 21 up is an API level.
func AndroidAPI(s string) (int, error) {
	s = strings.TrimLeft(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "api"), "-_ ")
	best := 0
	for api, v := range oldAndroid {
		if strings.EqualFold(v, s) || strings.HasPrefix(v, s+".") {
			best = max(best, api)
		}
	}
	if best > 0 {
		return best, nil
	}
	n, err := strconv.Atoi(s)
	switch {
	case err != nil:
		return 0, fmt.Errorf("%q is not an Android version (15) or API level (35)", s)
	case n >= 21:
		return n, nil
	case n >= 13:
		return n + 20, nil
	}
	return 0, fmt.Errorf("Android %s is older than the emulator runs (5.0, API 21)", s)
}

// NormalizeOS is an asked-for OS version as devices carry it: Android's
// "35" or "api-35" is "15".
func NormalizeOS(platform, os string) (string, error) {
	if platform != Android || os == "" {
		return os, nil
	}
	api, err := AndroidAPI(os)
	if err != nil {
		return "", err
	}
	return AndroidVersion(api), nil
}

// tagRank orders system images: with the Play Store, with Google APIs,
// plain.
func tagRank(tag string) int {
	switch tag {
	case "google_apis_playstore":
		return 0
	case "google_apis":
		return 1
	case "default":
		return 2
	}
	return 3
}

var reAPIDir = regexp.MustCompile(`^android-(\d+)`)

// readImages are the system images installed in the SDK for abi, newest
// first, the best tag first within a version.
func readImages(sdk, abi string) []Runtime {
	dirs, _ := filepath.Glob(filepath.Join(sdk, "system-images", "android-*", "*", abi))
	var rts []Runtime
	for _, dir := range dirs {
		if !fileExists(filepath.Join(dir, "source.properties")) && !fileExists(filepath.Join(dir, "package.xml")) {
			continue
		}
		tag := filepath.Base(filepath.Dir(dir))
		plat := filepath.Base(filepath.Dir(filepath.Dir(dir)))
		m := reAPIDir.FindStringSubmatch(plat)
		if m == nil {
			continue // a preview, named by its codename
		}
		api, _ := strconv.Atoi(m[1])
		v := AndroidVersion(api)
		rts = append(rts, Runtime{
			Platform: Android, Version: v, API: api, Tag: tag,
			Name: fmt.Sprintf("Android %s (API %d), %s", v, api, tag),
			ID:   strings.Join([]string{"system-images", plat, tag, abi}, ";"),
		})
	}
	slices.SortStableFunc(rts, func(a, b Runtime) int {
		if a.API != b.API {
			return cmp.Compare(b.API, a.API)
		}
		return cmp.Compare(tagRank(a.Tag), tagRank(b.Tag))
	})
	return rts
}

// avdHome is where the emulator keeps its virtual devices.
func avdHome() string {
	if h := os.Getenv("ANDROID_AVD_HOME"); h != "" {
		return h
	}
	for _, k := range []string{"ANDROID_USER_HOME", "ANDROID_EMULATOR_HOME"} {
		if h := os.Getenv(k); h != "" {
			return filepath.Join(h, "avd")
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".android", "avd")
}

// readINI reads key=value lines.
func readINI(path string) map[string]string {
	kv := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return kv
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return kv
}

// readAVDs are the virtual devices in home, by name.
func readAVDs(home string) []Device {
	inis, _ := filepath.Glob(filepath.Join(home, "*.ini"))
	var devs []Device
	for _, ini := range inis {
		name := strings.TrimSuffix(filepath.Base(ini), ".ini")
		dir := readINI(ini)["path"]
		if !fileExists(dir) {
			dir = filepath.Join(home, name+".avd")
		}
		cfg := readINI(filepath.Join(dir, "config.ini"))
		d := Device{Platform: Android, Name: name, ID: name, Model: cfg["hw.device.name"], dir: dir}
		parts := strings.Split(strings.Trim(cfg["image.sysdir.1"], "/"), "/")
		if len(parts) == 4 {
			d.Image = strings.Join(parts, ";")
			if m := reAPIDir.FindStringSubmatch(parts[1]); m != nil {
				d.API, _ = strconv.Atoi(m[1])
				d.OS = AndroidVersion(d.API)
			}
		}
		devs = append(devs, d)
	}
	slices.SortStableFunc(devs, func(a, b Device) int {
		if a.API != b.API {
			return cmp.Compare(b.API, a.API)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return devs
}

// runningAVDs are the emulators running, by AVD name: their adb serials.
func runningAVDs(adb string) map[string]string {
	running := map[string]string{}
	if adb == "" {
		return running
	}
	o, err := exec.Command(adb, "devices").Output()
	if err != nil {
		return running
	}
	for _, line := range strings.Split(string(o), "\n") {
		serial, _, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if !strings.HasPrefix(serial, "emulator-") {
			continue
		}
		if n, err := exec.Command(adb, "-s", serial, "emu", "avd", "name").Output(); err == nil {
			running[strings.TrimSpace(firstLine(string(n)))] = serial
		}
	}
	return running
}

// AndroidList is the system images installed for this computer's ABI,
// newest first, and the virtual devices, the running ones with their
// serials.
func AndroidList(t AndroidTools) ([]Runtime, []Device) {
	devs := readAVDs(avdHome())
	running := runningAVDs(t.ADB)
	for i := range devs {
		if s, ok := running[devs[i].ID]; ok {
			devs[i].Running, devs[i].Serial = true, s
		}
	}
	return readImages(t.SDK, HostABI()), devs
}

var rePixel = regexp.MustCompile(`^pixel_(\d+)$`)

// AndroidModels are the device profiles avdmanager knows: pixel_8, ...
func AndroidModels(l *out.Logger, t AndroidTools) ([]Model, error) {
	o, err := command(l, t.env(), "", t.AVDManager, "list", "device", "-c")
	if err != nil {
		return nil, fmt.Errorf("avdmanager list device: %s", lastLine(o))
	}
	var models []Model
	for _, line := range strings.Split(o, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Warning") || strings.HasPrefix(line, "[") || strings.HasPrefix(line, "Loading") {
			continue
		}
		models = append(models, Model{Name: line, ID: line})
	}
	return models, nil
}

// defaultAndroidModel is the newest plain Pixel phone (pixel_9), else
// medium_phone, else the first.
func defaultAndroidModel(models []Model) (Model, bool) {
	best, n := Model{}, -1
	for _, m := range models {
		if s := rePixel.FindStringSubmatch(m.ID); s != nil {
			if k, _ := strconv.Atoi(s[1]); k > n {
				best, n = m, k
			}
		}
	}
	if n >= 0 {
		return best, true
	}
	for _, m := range models {
		if m.ID == "medium_phone" {
			return m, true
		}
	}
	if len(models) > 0 {
		return models[0], true
	}
	return Model{}, false
}

// CreateAndroid makes a virtual device: the newest system image matching
// version and tag (the Play Store's first), the model named (the newest
// Pixel when empty), called name (Pixel_9_API_35 when empty).
func CreateAndroid(l *out.Logger, t AndroidTools, rts []Runtime, version, model, tag, name string) (Device, error) {
	if tag != "" {
		rts = slices.DeleteFunc(slices.Clone(rts), func(r Runtime) bool { return r.Tag != tag })
	}
	rt, err := PickRuntime(rts, Android, version)
	if err != nil {
		return Device{}, err
	}
	models, err := AndroidModels(l, t)
	if err != nil {
		return Device{}, err
	}
	m, ok := defaultAndroidModel(models)
	if model != "" {
		m, ok = pickModel(models, model)
	}
	if !ok {
		return Device{}, out.Fix(fmt.Errorf("no device profile %q", model), "", "`relix devices models android` lists them")
	}
	if name == "" {
		id := []rune(m.ID)
		if len(id) > 0 {
			id[0] = []rune(strings.ToUpper(string(id[0])))[0]
		}
		name = fmt.Sprintf("%s_API_%d", string(id), rt.API)
	}
	name = strings.Trim(reSafeName.ReplaceAllString(name, "_"), "_")
	if o, err := command(l, t.env(), "no\n", t.AVDManager, "create", "avd", "-n", name, "-k", rt.ID, "-d", m.ID); err != nil {
		return Device{}, fmt.Errorf("avdmanager create avd: %s", lastLine(o))
	}
	return Device{Platform: Android, Name: name, ID: name, OS: rt.Version, API: rt.API, Model: m.ID, Image: rt.ID}, nil
}

// BootAndroid starts the emulator on its own, so it outlives this
// command, and waits until Android has booted. headless runs it without
// a window (CI). Its output goes to logFile.
func BootAndroid(l *out.Logger, t AndroidTools, d Device, logFile string, headless bool) (Device, error) {
	if !d.Running {
		args := []string{"-avd", d.ID, "-no-boot-anim"}
		if headless {
			args = append(args, "-no-window", "-no-audio")
		}
		f, err := os.Create(logFile)
		if err != nil {
			return d, err
		}
		defer f.Close()
		l.Debug("$ %s %s  (output: %s)", t.Emulator, strings.Join(args, " "), logFile)
		c := exec.Command(t.Emulator, args...)
		c.Env = append(os.Environ(), t.env()...)
		c.Stdout, c.Stderr = f, f
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			return d, fmt.Errorf("starting the emulator: %w", err)
		}
		exited := make(chan error, 1)
		go func() { exited <- c.Wait() }()
		_, err = waitFor(l, 3*time.Minute, "the emulator to start", exited, func() (bool, error) {
			d.Serial = runningAVDs(t.ADB)[d.ID]
			return d.Serial != "", nil
		})
		if err != nil {
			return d, out.Fix(err, URLEmulator, "its output: "+logFile, "check the AVD in Android Studio > Device Manager, or make a new one: relix devices create android")
		}
		d.Running = true
	}
	_, err := waitFor(l, 5*time.Minute, "Android to boot", nil, func() (bool, error) {
		o, _ := exec.Command(t.ADB, "-s", d.Serial, "shell", "getprop", "sys.boot_completed").Output()
		return strings.TrimSpace(string(o)) == "1", nil
	})
	return d, err
}

// waitFor polls done every 2 seconds until it is true, the process
// exits, or limit passes, saying so every 20 seconds.
func waitFor(l *out.Logger, limit time.Duration, what string, exited <-chan error, done func() (bool, error)) (bool, error) {
	start := time.Now()
	beat := start
	for {
		if ok, err := done(); ok || err != nil {
			return ok, err
		}
		select {
		case err := <-exited:
			return false, fmt.Errorf("the emulator quit while waiting for %s (%v)", what, err)
		case <-time.After(2 * time.Second):
		}
		if time.Since(start) > limit {
			return false, fmt.Errorf("gave up waiting for %s after %s", what, out.Since(start))
		}
		if time.Since(beat) > 20*time.Second {
			beat = time.Now()
			l.Info("… still waiting for %s (%s)", what, out.Since(start))
		}
	}
}

// ShutdownAndroid stops the emulator.
func ShutdownAndroid(l *out.Logger, t AndroidTools, d Device) error {
	if !d.Running {
		return nil
	}
	if o, err := command(l, nil, "", t.ADB, "-s", d.Serial, "emu", "kill"); err != nil {
		return fmt.Errorf("adb emu kill: %s", lastLine(o))
	}
	return nil
}

// DeleteAndroid deletes the virtual device and its data.
func DeleteAndroid(l *out.Logger, t AndroidTools, d Device) error {
	if d.Running {
		return out.Fix(fmt.Errorf("%s is running", d.Name), "", "relix devices shutdown "+d.Name+", then delete it")
	}
	if o, err := command(l, t.env(), "", t.AVDManager, "delete", "avd", "-n", d.ID); err != nil {
		return fmt.Errorf("avdmanager delete avd: %s", lastLine(o))
	}
	return nil
}

// ImagePackage is the SDK package of a system image: the API level, the
// tag (Google Play's when empty), this computer's ABI.
func ImagePackage(api int, tag string) string {
	if tag == "" {
		tag = "google_apis_playstore"
	}
	return fmt.Sprintf("system-images;android-%d;%s;%s", api, tag, HostABI())
}

// DownloadAndroid installs a system image with sdkmanager, on the
// terminal: Google's license is accepted there, once.
func DownloadAndroid(l *out.Logger, t AndroidTools, pkg string) error {
	if t.SDKManager == "" {
		return out.Fix(errors.New("sdkmanager is not installed"), URLSDKManager, "Android Studio > Settings > Android SDK > SDK Tools: tick Android SDK Command-line Tools")
	}
	l.Line("  $ %s %s", t.SDKManager, pkg)
	c := exec.Command(t.SDKManager, pkg)
	c.Env = append(os.Environ(), t.env()...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return out.Fix(fmt.Errorf("sdkmanager %s: %w", pkg, err), URLSDKManager,
			"no terminal for the license (CI)? accept them first: yes | sdkmanager --licenses",
			"or Android Studio > Settings > Android SDK > SDK Platforms > Show Package Details")
	}
	return nil
}

// InstallAndroid installs the APK on the running emulator.
func InstallAndroid(l *out.Logger, t AndroidTools, d Device, apk string) error {
	o, err := command(l, nil, "", t.ADB, "-s", d.Serial, "install", "-r", "-t", apk)
	if err != nil || !strings.Contains(o, "Success") {
		return fmt.Errorf("adb install: %s", lastLine(o))
	}
	return nil
}

// PackageOf is the APK's application ID, read with the newest build
// tools' aapt2 (empty when it can't be).
func PackageOf(t AndroidTools, apk string) string {
	tools := globDirs(filepath.Join(t.SDK, "build-tools", "*"))
	slices.SortFunc(tools, func(a, b string) int { return newestFirst(filepath.Base(a), filepath.Base(b)) })
	for _, dir := range tools {
		if aapt := exe(filepath.Join(dir, "aapt2")); aapt != "" {
			if o, err := exec.Command(aapt, "dump", "packagename", apk).Output(); err == nil {
				return strings.TrimSpace(string(o))
			}
		}
	}
	return ""
}

// LaunchAndroid starts the app's launcher activity, stopping a copy
// already running. With logs, its log follows until Ctrl-C.
func LaunchAndroid(l *out.Logger, t AndroidTools, d Device, pkg string, logs bool) error {
	adb := func(args ...string) (string, error) {
		return command(l, nil, "", t.ADB, append([]string{"-s", d.Serial}, args...)...)
	}
	o, _ := adb("shell", "cmd", "package", "resolve-activity", "--brief", "-c", "android.intent.category.LAUNCHER", pkg)
	if act := lastLine(o); strings.Contains(act, "/") {
		if o, err := adb("shell", "am", "start", "-S", "-n", act); err != nil || strings.Contains(o, "Error") {
			return fmt.Errorf("am start %s: %s", act, lastLine(o))
		}
	} else if o, err := adb("shell", "monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1"); err != nil {
		return fmt.Errorf("%s has no launcher activity: %s", pkg, lastLine(o))
	}
	if !logs {
		return nil
	}
	var pid string
	waitFor(l, 10*time.Second, "the app's process", nil, func() (bool, error) {
		o, _ := adb("shell", "pidof", pkg)
		pid = strings.TrimSpace(o)
		return pid != "", nil
	})
	if pid == "" {
		return fmt.Errorf("%s isn't running: it may have crashed at once (adb logcat shows why)", pkg)
	}
	l.Info("the app's log follows; Ctrl-C stops following (the app keeps running)")
	c := exec.Command(t.ADB, "-s", d.Serial, "logcat", "--pid="+pid)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return followed(c.Run())
}

// command runs a short command, with stdin, and returns what it printed.
func command(l *out.Logger, env []string, stdin, name string, args ...string) (string, error) {
	l.Debug("$ %s %s", name, strings.Join(out.QuoteAll(args), " "))
	c := exec.Command(name, args...)
	c.Env = append(os.Environ(), env...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	b, err := c.CombinedOutput()
	return string(b), err
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return p != "" && err == nil
}
