package config

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite config.toml.example")

// config.toml.example is what Write makes for a typical app; it must not
// drift from the template. go test ./internal/config -run TestExample -update
func TestExample(t *testing.T) {
	c := Default()
	c.App.Name = "My App"
	c.Hooks.BeforeIOS = "make ios BUILD=$RELIX_BUILD"
	c.Hooks.BeforeAndroid = "make android BUILD=$RELIX_BUILD"
	c.IOS.BundleID, c.IOS.TeamID = "com.example.myapp", "ABCDE12345"
	c.IOS.Project, c.IOS.Scheme = "ios/MyApp.xcodeproj", "MyApp"
	c.IOS.Groups = []string{"Team"}
	c.IOS.API = ASC{KeyID: "ABC123DEF4", IssuerID: "01234567-89ab-cdef-0123-456789abcdef", KeyFile: ".relix/AuthKey_ABC123DEF4.p8"}
	c.Android.Package = "com.example.myapp"
	c.Android.ContactEmail, c.Android.ContactWebsite = "support@example.com", "https://example.com"
	c.Android.Signing.Password = "made-by-relix-android-keystore"
	got, err := c.Render()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "config.toml.example")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != string(got) {
		t.Fatalf("config.toml.example is stale: go test ./internal/config -run TestExample -update (%v)", err)
	}
	// And it loads.
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, Dir), 0o700)
	os.WriteFile(filepath.Join(dir, Dir, File), got, 0o600)
	if _, err := Load(filepath.Join(dir, Dir, File)); err != nil {
		t.Fatal(err)
	}
}
