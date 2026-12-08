// Package gradle builds and signs an Android App Bundle, and makes and
// checks the upload key.
//
// The bundle is signed with Android Studio's own signing properties
// (android.injected.signing.*), given to Gradle through the environment
// so no password shows in a process list: a project's build.gradle needs
// no signing code. The version reaches Gradle the same way, as the
// properties relix.versionName and relix.versionCode.
package gradle

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ella.to/relix/internal/out"
)

// JavaHome finds a JDK for Gradle: JAVA_HOME if it points at one, else
// Android Studio's own (what Google builds Android with), else the
// system's.
func JavaHome() (dir, from string) {
	if h := os.Getenv("JAVA_HOME"); h != "" && exists(filepath.Join(h, "bin", "java")) {
		return h, "JAVA_HOME"
	}
	home, _ := os.UserHomeDir()
	for _, h := range []string{
		"/Applications/Android Studio.app/Contents/jbr/Contents/Home",
		filepath.Join(home, "Applications/Android Studio.app/Contents/jbr/Contents/Home"),
		"/opt/android-studio/jbr",
	} {
		if exists(filepath.Join(h, "bin", "java")) {
			return h, "Android Studio's JDK"
		}
	}
	if o, err := exec.Command("/usr/libexec/java_home").Output(); err == nil {
		if h := strings.TrimSpace(string(o)); exists(filepath.Join(h, "bin", "java")) {
			return h, "/usr/libexec/java_home"
		}
	}
	if p, err := exec.LookPath("java"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Dir(filepath.Dir(r)), "java on the PATH"
		}
	}
	return "", ""
}

// MinJava is the oldest JDK the Android Gradle plugin (8.x) runs on.
const MinJava = 17

// JavaVersion is the JDK's major version (17, 21, ...) and its version line.
func JavaVersion(java string) (int, string, error) {
	o, err := exec.Command(filepath.Join(java, "bin", "java"), "-version").CombinedOutput()
	if err != nil {
		return 0, "", fmt.Errorf("%s/bin/java -version: %v", java, err)
	}
	m := regexp.MustCompile(`version "(\d+)(?:\.(\d+))?`).FindStringSubmatch(string(o))
	if m == nil {
		return 0, firstLine(string(o)), fmt.Errorf("no version in %q", firstLine(string(o)))
	}
	major, _ := strconv.Atoi(m[1])
	if major == 1 && m[2] != "" { // 1.8 is Java 8
		major, _ = strconv.Atoi(m[2])
	}
	return major, firstLine(string(o)), nil
}

// SDK finds the Android SDK.
func SDK() string {
	home, _ := os.UserHomeDir()
	for _, h := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(home, "Library/Android/sdk"), filepath.Join(home, "Android/Sdk")} {
		if h != "" && exists(filepath.Join(h, "platform-tools")) {
			return h
		}
	}
	return ""
}

// Key is the upload key.
type Key struct {
	Keystore, Alias, Password, KeyPassword string
}

// Fingerprint opens the keystore with the password, proof both are right,
// and returns the SHA-256 the Play Console shows for the upload key.
func Fingerprint(l *out.Logger, java string, k Key) (string, error) {
	o, err := l.Output("", []string{"RELIX_KS_PASS=" + k.Password}, filepath.Join(java, "bin", "keytool"),
		"-list", "-v", "-keystore", k.Keystore, "-alias", k.Alias, "-storepass:env", "RELIX_KS_PASS")
	if err != nil {
		return "", fmt.Errorf("cannot open %s with alias %q: wrong password or alias? (%s)", k.Keystore, k.Alias, firstLine(o))
	}
	return sha256Line(o), nil
}

// MakeKey makes a new upload key: PKCS12, RSA 4096, valid about 27 years,
// with a random password, which it returns.
func MakeKey(l *out.Logger, java, keystore, alias, name string) (string, error) {
	if exists(keystore) {
		return "", fmt.Errorf("%s already exists; never replace an upload key Play knows (delete it by hand only if it was never used)", keystore)
	}
	if java == "" {
		return "", errors.New("no Java found: install Android Studio")
	}
	pw := make([]byte, 24)
	rand.Read(pw)
	pass := base64.RawURLEncoding.EncodeToString(pw)
	l.Secret(pass)
	if err := os.MkdirAll(filepath.Dir(keystore), 0o700); err != nil {
		return "", err
	}
	if err := l.Run("keytool", "", []string{"RELIX_KS_PASS=" + pass}, out.Matcher("Generating", "Storing", "error"),
		filepath.Join(java, "bin", "keytool"), "-genkeypair", "-v",
		"-storetype", "PKCS12", "-keystore", keystore, "-alias", alias,
		"-keyalg", "RSA", "-keysize", "4096", "-validity", "10000",
		"-dname", "CN="+name+", O="+name,
		"-storepass:env", "RELIX_KS_PASS", "-keypass:env", "RELIX_KS_PASS"); err != nil {
		return "", err
	}
	return pass, os.Chmod(keystore, 0o600)
}

// Options say what to build.
type Options struct {
	Project, Module string // the Gradle project (with gradlew) and app module
	Java, SDK       string
	Key             Key
	VersionName     string
	VersionCode     int
}

// Bundle builds the signed release bundle and returns its path.
func Bundle(l *out.Logger, o Options) (string, error) {
	gradlew := filepath.Join(o.Project, "gradlew")
	if !exists(gradlew) {
		return "", fmt.Errorf("no gradlew in %s: android.project must be the Gradle project", o.Project)
	}
	env := []string{
		"JAVA_HOME=" + o.Java, "ANDROID_HOME=" + o.SDK,
		"ORG_GRADLE_PROJECT_android.injected.signing.store.file=" + o.Key.Keystore,
		"ORG_GRADLE_PROJECT_android.injected.signing.store.password=" + o.Key.Password,
		"ORG_GRADLE_PROJECT_android.injected.signing.key.alias=" + o.Key.Alias,
		"ORG_GRADLE_PROJECT_android.injected.signing.key.password=" + o.Key.KeyPassword,
		"ORG_GRADLE_PROJECT_relix.versionName=" + o.VersionName,
		"ORG_GRADLE_PROJECT_relix.versionCode=" + strconv.Itoa(o.VersionCode),
		"RELIX_VERSION_NAME=" + o.VersionName, "RELIX_VERSION_CODE=" + strconv.Itoa(o.VersionCode),
	}
	outputs := filepath.Join(o.Project, o.Module, "build", "outputs", "bundle", "release")
	os.RemoveAll(outputs)
	show := out.Matcher("BUILD SUCCESSFUL", "BUILD FAILED", "FAILURE", "What went wrong", "error:", "e: ", "> Task :"+o.Module+":sign", "> Task :"+o.Module+":bundleRelease", "Downloading https://services.gradle.org")
	if err := l.Run("gradle", o.Project, env, show, "./gradlew", "--console=plain", "--no-daemon", ":"+o.Module+":bundleRelease"); err != nil {
		return "", err
	}
	found, _ := filepath.Glob(filepath.Join(outputs, "*.aab"))
	if len(found) != 1 {
		return "", fmt.Errorf("expected one .aab in %s, found %d", outputs, len(found))
	}
	return found[0], nil
}

// Signer is the certificate a bundle is signed with: its SHA-256 and
// owner, "" when it isn't signed.
func Signer(l *out.Logger, java, aab string) (sha, owner string) {
	o, _ := l.Output("", nil, filepath.Join(java, "bin", "keytool"), "-printcert", "-jarfile", aab)
	if m := regexp.MustCompile(`Owner: (.*)`).FindStringSubmatch(o); m != nil {
		owner = m[1]
	}
	return sha256Line(o), owner
}

// GradleSetting reads a setting (applicationId) out of the module's
// build.gradle or build.gradle.kts, for `relix init` to suggest.
func GradleSetting(module, key string) string {
	for _, name := range []string{"build.gradle", "build.gradle.kts"} {
		b, _ := os.ReadFile(filepath.Join(module, name))
		if m := regexp.MustCompile(key + `\s*=?\s*["']([^"']+)["']`).FindSubmatch(b); m != nil {
			return string(m[1])
		}
	}
	return ""
}

func sha256Line(keytool string) string {
	m := regexp.MustCompile(`SHA256:\s*([0-9A-F:]+)`).FindStringSubmatch(keytool)
	if m == nil {
		return ""
	}
	return m[1]
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Assemble builds an APK of the variant (debug, freeDebug, ...) for an
// emulator, with Gradle's daemon kept for the next run, and returns it.
func Assemble(l *out.Logger, o Options, variant string) (string, error) {
	gradlew := filepath.Join(o.Project, "gradlew")
	if !exists(gradlew) {
		return "", fmt.Errorf("no gradlew in %s: android.project must be the Gradle project", o.Project)
	}
	env := []string{"JAVA_HOME=" + o.Java, "ANDROID_HOME=" + o.SDK}
	if o.VersionCode > 0 {
		env = append(env,
			"ORG_GRADLE_PROJECT_relix.versionName="+o.VersionName,
			"ORG_GRADLE_PROJECT_relix.versionCode="+strconv.Itoa(o.VersionCode))
	}
	task := ":" + o.Module + ":assemble" + strings.ToUpper(variant[:1]) + variant[1:]
	show := out.Matcher("BUILD SUCCESSFUL", "BUILD FAILED", "FAILURE", "What went wrong", "error:", "e: ")
	if err := l.Run("gradle", o.Project, env, show, "./gradlew", "--console=plain", task); err != nil {
		return "", err
	}
	// The variant's APK is under its flavor and build type: freeDebug's
	// in apk/free/debug. Gradle leaves it as it was when up to date.
	apks := filepath.Join(o.Project, o.Module, "build", "outputs", "apk")
	var newest string
	var at time.Time
	filepath.WalkDir(apks, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".apk") {
			return nil
		}
		rel, _ := filepath.Rel(apks, filepath.Dir(p))
		if !strings.EqualFold(strings.ReplaceAll(rel, string(filepath.Separator), ""), variant) {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().After(at) {
			newest, at = p, fi.ModTime()
		}
		return nil
	})
	if newest == "" {
		return "", fmt.Errorf("%s made no .apk in %s", task, filepath.Join(o.Module, "build", "outputs", "apk"))
	}
	return newest, nil
}
