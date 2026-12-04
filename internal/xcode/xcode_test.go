package xcode

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectSetting(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "App.xcodeproj")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(proj, "project.pbxproj"), []byte(`
		PRODUCT_BUNDLE_IDENTIFIER = "$(BASE_ID).tests";
		PRODUCT_BUNDLE_IDENTIFIER = com.example.app;
		DEVELOPMENT_TEAM = ABCDE12345;
`), 0o644)
	if got := ProjectSetting(proj, "PRODUCT_BUNDLE_IDENTIFIER"); got != "com.example.app" {
		t.Fatalf("bundle %q", got)
	}
	if got := ProjectSetting(proj, "DEVELOPMENT_TEAM"); got != "ABCDE12345" {
		t.Fatalf("team %q", got)
	}
}
