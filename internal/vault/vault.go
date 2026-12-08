// Package vault keeps a project's secrets (store API keys, the upload key
// and its password, the Play service account) encrypted at rest, with
// post-quantum cryptography from ella.to/crypto (Go's standard library):
//
//   - ML-KEM-1024 (FIPS 203) encrypts the secrets to the vault's own key,
//     a fresh key for every save; HKDF-SHA-512 and AES-256-GCM seal them,
//     padded to a power of two so the file's size says little about them.
//   - ML-DSA-87 (FIPS 204) signs the whole vault, so any change to it, or
//     a vault swapped for another, is refused before anything is
//     decrypted. Its fingerprint is pinned in the project's config.
//   - The vault's private key is one random 256-bit root (never derived
//     from the passphrase), sealed with AES-256-GCM under a key stretched
//     from the passphrase with Argon2id (RFC 9106, 64 MiB, 3 passes): a new
//     passphrase re-seals only the key, and each guess costs 64 MiB.
//
// Everything sealed is bound by its additional data to the vault's public
// key, so no part can be moved from one vault to another.
//
// The format is relix-vault-2 (v2.go). Vaults in relix-vault-1 (v1.go:
// ML-KEM-768, ML-DSA-65) still open and keep their format until Upgrade.
package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"ella.to/crypto"
	"golang.org/x/crypto/argon2"
)

const minPhrase = 12

// The Argon2id cost: OWASP's and RFC 9106's second recommended setting
// is 64 MiB; three passes keep a guess near a quarter second.
var defaultKDF = KDF{Alg: "argon2id", Time: 3, MemoryKiB: 64 * 1024, Threads: 4}

// Errors a caller can tell apart.
var (
	ErrPassphrase = errors.New("wrong passphrase")
	ErrTampered   = errors.New("the vault's signature does not verify: it was changed outside relix, or is damaged")
	ErrNotPinned  = errors.New("the vault is not the one this project pins (vault.fingerprint in the config): it was replaced")
	ErrWeak       = fmt.Errorf("a passphrase needs at least %d characters", minPhrase)
)

type KDF struct {
	Alg       string `json:"alg"`
	Salt      []byte `json:"salt"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
}

// Secret is one stored value.
type Secret struct {
	Value   []byte    `json:"value"`
	Updated time.Time `json:"updated"`
}

// Vault is an unlocked vault: its secrets and the private key that seals
// and signs it again.
type Vault struct {
	Secrets map[string]Secret
	format  string
	kdf     KDF
	kek     []byte             // the passphrase's key, to seal the identity again
	key     *crypto.PrivateKey // relix-vault-2
	v1      *v1                // relix-vault-1, until Upgrade
}

// New is an empty vault (relix-vault-2) with a fresh key, locked by
// passphrase.
func New(passphrase []byte) (*Vault, error) {
	if len([]rune(string(passphrase))) < minPhrase {
		return nil, ErrWeak
	}
	_, key, err := crypto.GenerateKey()
	if err != nil {
		return nil, err
	}
	k := defaultKDF
	k.Salt = random(16)
	return &Vault{Secrets: map[string]Secret{}, format: format2, kdf: k, kek: stretch(passphrase, k), key: key}, nil
}

// Set stores a secret.
func (v *Vault) Set(name string, value []byte) {
	v.Secrets[name] = Secret{Value: bytes.Clone(value), Updated: time.Now().UTC().Truncate(time.Second)}
}

// Get is a secret's value, if stored.
func (v *Vault) Get(name string) ([]byte, bool) {
	s, ok := v.Secrets[name]
	return s.Value, ok
}

// Names are the stored secrets' names, sorted.
func (v *Vault) Names() []string { return slices.Sorted(maps.Keys(v.Secrets)) }

// Format is the vault's format: relix-vault-2, or relix-vault-1 until
// Upgrade.
func (v *Vault) Format() string { return v.format }

// Algorithms names the vault's encryption and signature.
func (v *Vault) Algorithms() string { return Algorithms(v.format) }

// Algorithms names a format's encryption and signature.
func Algorithms(format string) string {
	if format == format1 {
		return "ML-KEM-768, ML-DSA-65"
	}
	return kemName2 + ", " + sigName2
}

// Current is the format New and Upgrade make.
const Current = format2

// Fingerprint identifies the vault's keys: what the config pins.
func (v *Vault) Fingerprint() string {
	if v.v1 != nil {
		return fingerprint1(v.v1.dk.EncapsulationKey().Bytes(), v.v1.sk.PublicKey().Bytes())
	}
	pub, _ := v.key.PublicKey().Encode()
	return fingerprint2(pub)
}

// Upgrade moves a relix-vault-1 vault to relix-vault-2 from its next Seal
// on: a new key, so a new Fingerprint to pin. The secrets and the
// passphrase stay. It reports whether there was anything to do.
func (v *Vault) Upgrade() (bool, error) {
	if v.format == format2 {
		return false, nil
	}
	_, key, err := crypto.GenerateKey()
	if err != nil {
		return false, err
	}
	v.format, v.key, v.v1 = format2, key, nil
	return true, nil
}

// ChangePassphrase locks the vault with another passphrase from its next
// Seal on; the keys and secrets stay as they are.
func (v *Vault) ChangePassphrase(passphrase []byte) error {
	if len([]rune(string(passphrase))) < minPhrase {
		return ErrWeak
	}
	v.kdf.Salt = random(16)
	v.kek = stretch(passphrase, v.kdf)
	return nil
}

// Seal is the vault's file, in its format.
func (v *Vault) Seal() ([]byte, error) {
	if v.format == format1 {
		return v.seal1()
	}
	return v.seal2()
}

// formatOf is a vault file's format, read before anything is trusted.
func formatOf(raw []byte) (string, error) {
	var f struct{ Format string }
	if err := json.Unmarshal(raw, &f); err != nil {
		return "", fmt.Errorf("not a relix vault: %w", err)
	}
	if f.Format != format1 && f.Format != format2 {
		return "", fmt.Errorf("not a relix vault this relix knows (format %q): a newer relix may", f.Format)
	}
	return f.Format, nil
}

// FormatOf is a vault file's format, without checking anything else.
func FormatOf(raw []byte) (string, error) { return formatOf(raw) }

// Verify checks the file's signature, and when pin is given, that it is
// the pinned vault; it needs no passphrase. It returns the fingerprint.
func Verify(raw []byte, pin string) (string, error) {
	fm, err := formatOf(raw)
	if err != nil {
		return "", err
	}
	if fm == format1 {
		f, err := parse1(raw)
		if err != nil {
			return "", err
		}
		return verify1(f, pin)
	}
	f, pub, err := parse2(raw)
	if err != nil {
		return "", err
	}
	return verify2(f, pub, pin)
}

// Open checks the signature (and the pin), unlocks the identity with the
// passphrase and decrypts the secrets.
func Open(raw, passphrase []byte, pin string) (*Vault, error) {
	fm, err := formatOf(raw)
	if err != nil {
		return nil, err
	}
	var kdf KDF
	var open func(kek []byte) (*Vault, error)
	if fm == format1 {
		f, err := parse1(raw)
		if err != nil {
			return nil, err
		}
		if _, err := verify1(f, pin); err != nil {
			return nil, err
		}
		kdf, open = f.KDF, func(kek []byte) (*Vault, error) { return open1(f, kek) }
	} else {
		f, pub, err := parse2(raw)
		if err != nil {
			return nil, err
		}
		if _, err := verify2(f, pub, pin); err != nil {
			return nil, err
		}
		kdf, open = f.KDF, func(kek []byte) (*Vault, error) { return open2(f, pub, kek) }
	}
	if kdf.Alg != "argon2id" || kdf.Time == 0 || kdf.MemoryKiB < 8*1024 || kdf.Threads == 0 || len(kdf.Salt) < 16 {
		return nil, errors.New("the vault's key derivation settings are not ones relix makes")
	}
	kek := stretch(passphrase, kdf)
	v, err := open(kek)
	if err != nil {
		clear(kek)
		return nil, err
	}
	return v, nil
}

// Close forgets the passphrase's key and the secrets, as far as Go lets
// memory be wiped.
func (v *Vault) Close() {
	clear(v.kek)
	for _, s := range v.Secrets {
		clear(s.Value)
	}
	clear(v.Secrets)
}

func stretch(passphrase []byte, k KDF) []byte {
	return argon2.IDKey(passphrase, k.Salt, k.Time, k.MemoryKiB, k.Threads, kekSize)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}
