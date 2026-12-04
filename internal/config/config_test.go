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
	got.Root, got.Path, got.Sources = c.Root, c.Path, c.Sources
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

// The environment wins over the vault, the vault over the file; the
// keystore from the vault reaches Gradle as a private temporary file.
func TestSecretsPrecedence(t *testing.T) {
	root := t.TempDir()
	c := Default()
	c.Path = filepath.Join(root, Dir, File)
	c.Android.Signing.Password = "from-file"
	c.IOS.API.KeyFile = "AuthKey_X.p8"
	os.WriteFile(filepath.Join(root, "AuthKey_X.p8"), []byte("p8"), 0o600)
	c.Write()

	if plain := mustLoad(t, c.Path).Plaintext(); string(plain[SlotASCKey]) != "p8" || string(plain[SlotKeystorePassword]) != "from-file" {
		t.Fatalf("plaintext: %v", plain)
	}

	t.Setenv("RELIX_KEYSTORE_PASSWORD", "from-env")
	got := mustLoad(t, c.Path)
	vault := map[string][]byte{SlotKeystorePassword: []byte("from-vault"), SlotKeystore: []byte("jks"), SlotASCKey: []byte("vault-p8")}
	got.UseSecrets(func(n string) ([]byte, bool) { v, ok := vault[n]; return v, ok })
	if got.Android.Signing.Password != "from-env" || got.IOS.API.Key != "vault-p8" || got.Sources[SlotASCKey] != "vault" {
		t.Fatalf("%q %q %v", got.Android.Signing.Password, got.IOS.API.Key, got.Sources)
	}
	path, done, err := got.KeystorePath()
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	b, _ := os.ReadFile(path)
	if string(b) != "jks" || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%q %v", b, fi.Mode())
	}
	done()
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the temporary keystore was left behind")
	}

	// Edit changes the file without writing the environment into it.
	Edit(c.Path, func(c *Config) error { c.Vault.Fingerprint = "sha256:x"; return nil })
	os.Unsetenv("RELIX_KEYSTORE_PASSWORD")
	if e := mustLoad(t, c.Path); e.Vault.Fingerprint != "sha256:x" || e.Android.Signing.Password != "from-file" {
		t.Fatalf("edit: %+v", e.Android.Signing)
	}
}

func mustLoad(t *testing.T, p string) *Config {
	t.Helper()
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
