package gradle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ella.to/relix/internal/out"
)

func TestMakeKeyAndFingerprint(t *testing.T) {
	java, _ := JavaHome()
	if java == "" {
		t.Skip("no JDK")
	}
	dir := t.TempDir()
	l := out.New("", "test", 1, out.Options{})
	ks := filepath.Join(dir, "upload.jks")
	pass, err := MakeKey(l, java, ks, "upload", "Test App")
	if err != nil {
		t.Fatal(err)
	}
	fp, err := Fingerprint(l, java, Key{Keystore: ks, Alias: "upload", Password: pass})
	if err != nil || strings.Count(fp, ":") != 31 {
		t.Fatalf("fingerprint %q %v", fp, err)
	}
	if _, err := Fingerprint(l, java, Key{Keystore: ks, Alias: "upload", Password: "wrong"}); err == nil {
		t.Fatal("a wrong password opened the key")
	}
	if _, err := MakeKey(l, java, ks, "upload", "Test App"); err == nil {
		t.Fatal("an existing key was replaced")
	}
}

func TestGradleSetting(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "build.gradle.kts"), []byte("android {\n  defaultConfig {\n    applicationId = \"com.example.app\"\n  }\n}\n"), 0o644)
	if got := GradleSetting(dir, "applicationId"); got != "com.example.app" {
		t.Fatalf("%q", got)
	}
}
