package config

import (
	"os"
	"path/filepath"
	"testing"

	"ella.to/relix/internal/out"
)

func bad(rows []out.Setting) map[string]out.Setting {
	m := map[string]out.Setting{}
	for _, r := range rows {
		if r.Bad() {
			m[r.Key] = r
		}
	}
	return m
}

// Wrong values are caught, not only missing ones, each with a page to fix
// it on.
func TestSettingsProblems(t *testing.T) {
	root := t.TempDir()
	c := Default()
	c.Root = root
	c.App.Name = "Hokm"
	c.IOS.BundleID, c.IOS.TeamID, c.IOS.Scheme = "online.hokm", "abc", "Hokm"
	c.IOS.Project = "ios/Hokm.xcodeproj"
	c.IOS.API.KeyID, c.IOS.API.IssuerID = "ABC123DEF4", "not-a-uuid"
	c.IOS.API.KeyFile = ".relix/AuthKey_ZZZ999YYY8.p8"
	os.MkdirAll(filepath.Join(root, "ios/Hokm.xcodeproj"), 0o755)
	os.MkdirAll(filepath.Join(root, ".relix"), 0o700)
	os.WriteFile(filepath.Join(root, ".relix/AuthKey_ZZZ999YYY8.p8"), []byte("k"), 0o600)

	got := bad(c.IOSSettings())
	for _, k := range []string{"ios.team_id", "ios.api.issuer_id", "ios.api.key_file"} {
		if _, ok := got[k]; !ok {
			t.Errorf("%s should be wrong", k)
		}
	}
	if _, ok := got["ios.bundle_id"]; ok || len(got) != 3 {
		t.Errorf("wrong: %v", got)
	}
	if got["ios.api.key_file"].Link != URLASCKeys {
		t.Errorf("no link: %+v", got["ios.api.key_file"])
	}

	c.Android.Package, c.Android.ReleaseStatus = "1bad", "done"
	os.WriteFile(filepath.Join(root, ".relix/play-service-account.json"), []byte(`{"type":"authorized_user"}`), 0o600)
	got = bad(c.AndroidSettings(true))
	for _, k := range []string{"android.package", "android.project", "android.signing.keystore", "android.signing.password", "android.play.service_account", "android.release_status"} {
		if _, ok := got[k]; !ok {
			t.Errorf("%s should be wrong", k)
		}
	}
}
