package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// What Write saves, Load reads back the same; the environment wins for
// secrets; a typo is an error, not a silent default.
func TestWriteAndLoad(t *testing.T) {
	root := t.TempDir()
	c := Default()
	c.Path = filepath.Join(root, Dir, File)
	c.App.Name = `Hokm "online"`
	c.IOS.BundleID, c.IOS.Groups = "online.hokm.mobile", []string{"Team", "Friends"}
	c.Android.Package, c.Android.Signing.Password = "online.hokm.mobile", `p@ss\word`
	c.Version.BuildOffset = 12
	if err := c.Write(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(c.Path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	sub := filepath.Join(root, "a", "b")
	os.MkdirAll(sub, 0o755)
	os.Chdir(sub)
	got, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != root && filepath.Base(got.Root) != filepath.Base(root) {
		t.Fatalf("root %q", got.Root)
	}
	got.Root, got.Path = c.Root, c.Path
	if !reflect.DeepEqual(got, c) {
		t.Fatalf("read back\n%+v\nwant\n%+v", got, c)
	}

	t.Setenv("RELIX_KEYSTORE_PASSWORD", "from-env")
	if got, _ := Load(c.Path); got.Android.Signing.Password != "from-env" {
		t.Fatal("the environment didn't win")
	}

	os.WriteFile(c.Path, []byte("[ios]\nbundel_id = \"x\"\n"), 0o600)
	if _, err := Load(c.Path); err == nil {
		t.Fatal("a misspelt setting was accepted")
	}
}
