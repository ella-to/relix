// Package config is a project's Relix settings: one file, written by
// `relix init`, holding everything the commands need for one app in both
// stores, credentials included.
//
//	<project>/
//	└── .relix/                      git-ignored
//	    ├── config.toml              this file: settings, no secrets once there is a vault
//	    ├── vault                    the secrets, encrypted (package vault; `relix vault`)
//	    ├── logs/                    every run's logs
//	    └── build/                   archives, bundles, reports
//
// The secrets are the App Store Connect key, the Android upload key and its
// passwords, and the Play service account. They come, in this order of
// precedence, from the environment (CI), from the vault (unlocked with its
// passphrase), or from plaintext files and fields named here (before
// `relix vault init` moves them into the vault).
//
// Relative paths in the file are from the project (the folder holding
// .relix). The environment's secrets win over everything:
//
//	RELIX_ASC_KEY                  the .p8 key's contents
//	RELIX_ASC_KEY_ID, RELIX_ASC_ISSUER_ID
//	RELIX_KEYSTORE_BASE64          the upload key, base64
//	RELIX_KEYSTORE_PASSWORD, RELIX_KEY_PASSWORD
//	RELIX_PLAY_SERVICE_ACCOUNT     the service account JSON's contents
package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Dir is the project's Relix folder, and File its settings.
const (
	Dir  = ".relix"
	File = "config.toml"
)

type Config struct {
	App     App     `toml:"app"`
	Version Version `toml:"version"`
	Hooks   Hooks   `toml:"hooks"`
	IOS     IOS     `toml:"ios"`
	Android Android `toml:"android"`
	Vault   Vault   `toml:"vault"`

	// Sources says where each secret in memory came from ("environment",
	// "vault"), by vault slot name, for the settings tables.
	Sources map[string]string `toml:"-"`

	// Root is the project: the folder holding .relix. Path is the file.
	Root string `toml:"-"`
	Path string `toml:"-"`
}

type App struct {
	Name string `toml:"name"`
}

// Version is how versions come from git (package version).
type Version struct {
	// BuildOffset is added to the commit count, for a project whose
	// stores already have higher build numbers than its history.
	BuildOffset int `toml:"build_offset"`
}

// Vault pins the project's vault: the fingerprint of its keys, so a
// vault swapped for another is refused.
type Vault struct {
	Fingerprint string `toml:"fingerprint"`
}

// Hooks are shell commands run from the project before the native build,
// with RELIX_VERSION, RELIX_STORE_VERSION, RELIX_BUILD and RELIX_PLATFORM
// set: building a Go library with gomobile or ebitenmobile, a web bundle
// for a WebView, generated code.
type Hooks struct {
	BeforeIOS     string `toml:"before_ios"`
	BeforeAndroid string `toml:"before_android"`
}

type IOS struct {
	Enabled  bool   `toml:"enabled"`
	BundleID string `toml:"bundle_id"`
	TeamID   string `toml:"team_id"`
	// Project or Workspace: the Xcode project to archive; Scheme in it.
	Project       string   `toml:"project"`
	Workspace     string   `toml:"workspace"`
	Scheme        string   `toml:"scheme"`
	Configuration string   `toml:"configuration"`
	Groups        []string `toml:"testflight_groups"`
	WaitMinutes   int      `toml:"wait_minutes"`
	// VersionFile, when set, is an .xcconfig rewritten with
	// MARKETING_VERSION and CURRENT_PROJECT_VERSION before each build (the
	// archive also gets them as build settings either way).
	VersionFile string `toml:"version_file"`
	// Screenshots holds a folder per display type (store.go):
	// iphone-6.9/, iphone-6.5/, iphone-6.3/, ipad-13/.
	Screenshots string `toml:"screenshots"`
	// Locale is the App Store localization the screenshots go to; empty
	// is the app's primary language.
	Locale string `toml:"locale"`
	API    ASC    `toml:"api"`
}

// ASC is the App Store Connect API key: Users and Access > Integrations.
type ASC struct {
	KeyID    string `toml:"key_id"`
	IssuerID string `toml:"issuer_id"`
	KeyFile  string `toml:"key_file"`
	// Key is the key's contents (RELIX_ASC_KEY), never in the file.
	Key string `toml:"-"`
}

type Android struct {
	Enabled bool   `toml:"enabled"`
	Package string `toml:"package"`
	// Project is the Gradle project (the folder with gradlew); Module the
	// app module in it.
	Project string `toml:"project"`
	Module  string `toml:"module"`
	// Track is where a release goes: internal, alpha (closed testing),
	// beta (open testing) or production.
	Track         string `toml:"track"`
	ReleaseStatus string `toml:"release_status"`
	ReleaseNotes  string `toml:"release_notes"`
	// VersionFile, when set, is a .properties file rewritten with
	// versionName and versionCode before each build (Gradle also gets them
	// as -Prelix.versionName / -Prelix.versionCode either way).
	VersionFile string `toml:"version_file"`
	// Listing holds the store listing (listing.go in package play).
	Listing        string  `toml:"listing"`
	Language       string  `toml:"language"`
	ContactEmail   string  `toml:"contact_email"`
	ContactWebsite string  `toml:"contact_website"`
	Signing        Signing `toml:"signing"`
	Play           Play    `toml:"play"`
}

// Signing is the upload key every bundle is signed with.
type Signing struct {
	Keystore    string `toml:"keystore"`
	Alias       string `toml:"alias"`
	Password    string `toml:"password"`
	KeyPassword string `toml:"key_password"` // empty: Password
	// Data is the keystore itself when it came from the vault or the
	// environment, never in the file.
	Data []byte `toml:"-"`
}

// Play is the Google Cloud service account the Play Console has invited.
type Play struct {
	ServiceAccount string `toml:"service_account"`
	// Account is its JSON (RELIX_PLAY_SERVICE_ACCOUNT), never in the file.
	Account string `toml:"-"`
}

// ErrNoConfig: no .relix/config.toml here or above.
var ErrNoConfig = errors.New("no " + Dir + "/" + File + " here or in any folder above: run `relix init` in the project")

// Find is the config file for the project dir is in: dir's or the
// nearest parent's.
func Find(dir string) (string, error) {
	dir, _ = filepath.Abs(dir)
	for {
		p := filepath.Join(dir, Dir, File)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNoConfig
		}
		dir = parent
	}
}

// Load reads the file at path (Find's, when empty), fills in defaults,
// and lets the environment override the secrets.
func Load(path string) (*Config, error) {
	if path == "" {
		wd, _ := os.Getwd()
		p, err := Find(wd)
		if err != nil {
			return nil, err
		}
		path = p
	}
	c := Default()
	md, err := toml.DecodeFile(path, c)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if bad := md.Undecoded(); len(bad) > 0 {
		var keys []string
		for _, k := range bad {
			keys = append(keys, k.String())
		}
		return nil, fmt.Errorf("%s: unknown settings %s (a typo?)", path, strings.Join(keys, ", "))
	}
	c.Path, _ = filepath.Abs(path)
	c.Root = filepath.Dir(filepath.Dir(c.Path))
	c.Sources = map[string]string{}
	c.fromEnv()
	return c, nil
}

// Edit changes the file itself: fn gets it as written (no environment
// overrides, no vault), and it is saved after.
func Edit(path string, fn func(*Config) error) error {
	c := Default()
	if _, err := toml.DecodeFile(path, c); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	c.Path, _ = filepath.Abs(path)
	c.Root = filepath.Dir(filepath.Dir(c.Path))
	if err := fn(c); err != nil {
		return err
	}
	return c.Write()
}

// Default is a config with every default filled in.
func Default() *Config {
	return &Config{
		IOS: IOS{
			Enabled: true, Configuration: "Release", WaitMinutes: 30,
			Screenshots: "store/ios",
		},
		Android: Android{
			Enabled: true, Project: "android", Module: "app",
			Track: "internal", ReleaseStatus: "completed",
			Listing: "store/android", Language: "en-US",
			Signing: Signing{Keystore: Dir + "/upload.jks", Alias: "upload"},
			Play:    Play{ServiceAccount: Dir + "/play-service-account.json"},
		},
	}
}

func (c *Config) fromEnv() {
	set := func(dst *string, key, slot string) {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			*dst = v
			if slot != "" {
				c.Sources[slot] = "environment"
			}
		}
	}
	set(&c.IOS.API.KeyID, "RELIX_ASC_KEY_ID", "")
	set(&c.IOS.API.IssuerID, "RELIX_ASC_ISSUER_ID", "")
	set(&c.IOS.API.Key, "RELIX_ASC_KEY", SlotASCKey)
	set(&c.Android.Signing.Password, "RELIX_KEYSTORE_PASSWORD", SlotKeystorePassword)
	set(&c.Android.Signing.KeyPassword, "RELIX_KEY_PASSWORD", SlotKeyPassword)
	set(&c.Android.Play.Account, "RELIX_PLAY_SERVICE_ACCOUNT", SlotServiceAccount)
	set(&c.Android.Track, "RELIX_PLAY_TRACK", "")
	if b64 := strings.TrimSpace(os.Getenv("RELIX_KEYSTORE_BASE64")); b64 != "" {
		if raw, err := base64.StdEncoding.DecodeString(b64); err == nil {
			c.Android.Signing.Data = raw
			c.Sources[SlotKeystore] = "environment"
		}
	}
}

// The vault's slots: the secrets Relix knows, by name.
const (
	SlotASCKey           = "ios.api.key"
	SlotKeystore         = "android.signing.keystore"
	SlotKeystorePassword = "android.signing.password"
	SlotKeyPassword      = "android.signing.key_password"
	SlotServiceAccount   = "android.play.service_account"
)

// Slot is one kind of secret: a file's contents, or a value.
type Slot struct {
	Name  string
	File  bool
	Usage string
}

var Slots = []Slot{
	{SlotASCKey, true, "the App Store Connect API key (AuthKey_<KEY ID>.p8)"},
	{SlotKeystore, true, "the Android upload key (upload.jks)"},
	{SlotKeystorePassword, false, "the upload key's keystore password"},
	{SlotKeyPassword, false, "the upload key's own password, when it differs"},
	{SlotServiceAccount, true, "the Google Play service account's JSON key"},
}

// SlotByName is the slot called name.
func SlotByName(name string) (Slot, bool) {
	for _, s := range Slots {
		if s.Name == name {
			return s, true
		}
	}
	return Slot{}, false
}

// VaultPath is the project's vault.
func (c *Config) VaultPath() string { return filepath.Join(c.Root, Dir, "vault") }

// UseSecrets fills the secrets from get (the vault) wherever the
// environment hasn't already.
func (c *Config) UseSecrets(get func(name string) ([]byte, bool)) {
	for _, s := range Slots {
		v, ok := get(s.Name)
		if !ok || c.Sources[s.Name] == "environment" {
			continue
		}
		switch s.Name {
		case SlotASCKey:
			c.IOS.API.Key = string(v)
		case SlotKeystore:
			c.Android.Signing.Data = bytes.Clone(v)
		case SlotKeystorePassword:
			c.Android.Signing.Password = string(v)
		case SlotKeyPassword:
			c.Android.Signing.KeyPassword = string(v)
		case SlotServiceAccount:
			c.Android.Play.Account = string(v)
		}
		c.Sources[s.Name] = "vault"
	}
}

// Plaintext are the secrets lying in the clear: the files and fields the
// config names, by slot. A vault makes them unnecessary.
func (c *Config) Plaintext() map[string][]byte {
	out := map[string][]byte{}
	read := func(slot, path string) {
		if path == "" {
			return
		}
		if b, err := os.ReadFile(c.Abs(path)); err == nil {
			out[slot] = b
		}
	}
	read(SlotASCKey, c.IOS.API.KeyFile)
	read(SlotKeystore, c.Android.Signing.Keystore)
	read(SlotServiceAccount, c.Android.Play.ServiceAccount)
	if c.Android.Signing.Password != "" && c.Sources[SlotKeystorePassword] == "" {
		out[SlotKeystorePassword] = []byte(c.Android.Signing.Password)
	}
	if c.Android.Signing.KeyPassword != "" && c.Sources[SlotKeyPassword] == "" {
		out[SlotKeyPassword] = []byte(c.Android.Signing.KeyPassword)
	}
	return out
}

// Abs is a path from the file made absolute: ~/ is the home folder, and
// a relative path is from the project.
func (c *Config) Abs(p string) string {
	if strings.HasPrefix(p, "~/") {
		h, _ := os.UserHomeDir()
		p = filepath.Join(h, p[2:])
	}
	if p != "" && !filepath.IsAbs(p) {
		p = filepath.Join(c.Root, p)
	}
	return p
}

// Rel is p relative to the project when inside it, for messages.
func (c *Config) Rel(p string) string {
	if r, err := filepath.Rel(c.Root, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

// LogDir and BuildDir are where runs keep their logs and their output.
func (c *Config) LogDir() string   { return filepath.Join(c.Root, Dir, "logs") }
func (c *Config) BuildDir() string { return filepath.Join(c.Root, Dir, "build") }

// ASCKey is the App Store Connect key: RELIX_ASC_KEY, else the file.
func (c *Config) ASCKey() ([]byte, error) {
	if c.IOS.API.Key != "" {
		return []byte(strings.ReplaceAll(c.IOS.API.Key, `\n`, "\n")), nil
	}
	if c.IOS.API.KeyFile == "" {
		return nil, errors.New("no App Store Connect key: set ios.api.key_file, or RELIX_ASC_KEY")
	}
	return os.ReadFile(c.Abs(c.IOS.API.KeyFile))
}

// ServiceAccount is the Play service account JSON:
// RELIX_PLAY_SERVICE_ACCOUNT, else the file.
func (c *Config) ServiceAccount() ([]byte, error) {
	if c.Android.Play.Account != "" {
		return []byte(c.Android.Play.Account), nil
	}
	return os.ReadFile(c.Abs(c.Android.Play.ServiceAccount))
}

// KeyPassword is the upload key's own password: the keystore's unless set.
func (s Signing) KeyPass() string {
	if s.KeyPassword != "" {
		return s.KeyPassword
	}
	return s.Password
}

// KeystorePath is the upload key's file: the keystore from the vault or
// the environment written to a temporary file only its owner can read
// (removed by done), else the configured one.
func (c *Config) KeystorePath() (path string, done func(), err error) {
	done = func() {}
	if c.Android.Signing.Data == nil {
		if strings.TrimSpace(os.Getenv("RELIX_KEYSTORE_BASE64")) != "" {
			return "", done, errors.New("RELIX_KEYSTORE_BASE64 is not base64")
		}
		return c.Abs(c.Android.Signing.Keystore), done, nil
	}
	f, err := os.CreateTemp("", "relix-*.jks") // mode 0600
	if err != nil {
		return "", done, err
	}
	defer f.Close()
	if _, err := f.Write(c.Android.Signing.Data); err != nil {
		os.Remove(f.Name())
		return "", done, err
	}
	return f.Name(), func() { os.Remove(f.Name()) }, nil
}
