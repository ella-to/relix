// Package vault keeps a project's secrets (store API keys, the upload key
// and its password, the Play service account) encrypted at rest, with
// post-quantum public-key cryptography from Go's standard library:
//
//   - ML-KEM-768 (FIPS 203, crypto/mlkem) encapsulates a fresh data key for
//     every save; HKDF-SHA256 (RFC 5869) turns its shared secret into an
//     AES-256-GCM key that seals the secrets.
//   - ML-DSA-65 (FIPS 204, crypto/mldsa) signs the whole vault, so any
//     change to it, or a vault swapped for another, is refused before
//     anything is decrypted. The signer's fingerprint is pinned in the
//     project's config.
//   - The two private keys are random (never derived from the passphrase)
//     and are sealed with AES-256-GCM under a key stretched from the
//     passphrase with Argon2id (RFC 9106), so changing the passphrase
//     re-seals the keys without touching the secrets' encryption, and
//     guessing it costs 64 MiB and three passes per try.
//
// The file is JSON, readable but opaque:
//
//	{
//	  "format": "relix-vault-1",
//	  "kdf":      {"alg": "argon2id", "salt": …, "time": 3, "memory_kib": 65536, "threads": 4},
//	  "kem": "ML-KEM-768", "kem_public": …,     the encapsulation key (1184 bytes)
//	  "sig": "ML-DSA-65",  "sig_public": …,     the verifying key (1952 bytes)
//	  "identity": {"nonce": …, "sealed": …},    both private keys' seeds, under the passphrase
//	  "data":     {"kem_ciphertext": …, "nonce": …, "sealed": …},
//	  "signature": …                            ML-DSA-65 over all of the above
//	}
//
// Everything sealed is bound by its additional data to the vault's public
// keys, so no part can be moved from one vault to another.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	format    = "relix-vault-1"
	sigCtx    = "relix vault 1" // ML-DSA-65 context string
	dataInfo  = "relix vault 1 data key"
	idAAD     = "relix vault 1 identity"
	kemSeed   = mlkem.SeedSize // 64
	sigSeed   = mldsa.PrivateKeySize
	minPhrase = 12
)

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

type sealed struct {
	KEMCiphertext []byte `json:"kem_ciphertext,omitempty"`
	Nonce         []byte `json:"nonce"`
	Sealed        []byte `json:"sealed"`
}

// file is the vault on disk. Field order is fixed, so json.Marshal of it
// (with Signature empty) is the exact message signed.
type file struct {
	Format    string `json:"format"`
	KDF       KDF    `json:"kdf"`
	KEM       string `json:"kem"`
	KEMPublic []byte `json:"kem_public"`
	Sig       string `json:"sig"`
	SigPublic []byte `json:"sig_public"`
	Identity  sealed `json:"identity"`
	Data      sealed `json:"data"`
	Signature []byte `json:"signature,omitempty"`
}

// Secret is one stored value.
type Secret struct {
	Value   []byte    `json:"value"`
	Updated time.Time `json:"updated"`
}

// Vault is an unlocked vault: its secrets and the private keys that seal
// and sign it again.
type Vault struct {
	Secrets map[string]Secret
	kdf     KDF
	kek     []byte // the passphrase's key, to seal the identity again
	dk      *mlkem.DecapsulationKey768
	sk      *mldsa.PrivateKey
}

// New is an empty vault with fresh keys, locked by passphrase.
func New(passphrase []byte) (*Vault, error) {
	if len([]rune(string(passphrase))) < minPhrase {
		return nil, ErrWeak
	}
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, err
	}
	sk, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, err
	}
	k := defaultKDF
	k.Salt = random(16)
	return &Vault{Secrets: map[string]Secret{}, kdf: k, kek: stretch(passphrase, k), dk: dk, sk: sk}, nil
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

// Fingerprint identifies the vault's keys: what the config pins.
func (v *Vault) Fingerprint() string {
	return fingerprint(v.dk.EncapsulationKey().Bytes(), v.sk.PublicKey().Bytes())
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

// Seal is the vault's file: the secrets encrypted to a fresh ML-KEM-768
// encapsulation, the identity under the passphrase, all signed.
func (v *Vault) Seal() ([]byte, error) {
	ek, pk := v.dk.EncapsulationKey().Bytes(), v.sk.PublicKey().Bytes()
	f := file{Format: format, KDF: v.kdf, KEM: "ML-KEM-768", KEMPublic: ek, Sig: "ML-DSA-65", SigPublic: pk}

	seeds := append(v.dk.Bytes(), v.sk.Bytes()...)
	defer clear(seeds)
	f.Identity = seal(v.kek, seeds, idAAD, ek, pk)

	plain, err := json.Marshal(v.Secrets)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	shared, ct := v.dk.EncapsulationKey().Encapsulate()
	key, err := hkdf.Key(sha256.New, shared, ct, dataInfo, 32)
	clear(shared)
	if err != nil {
		return nil, err
	}
	f.Data = seal(key, plain, dataInfo, ek, pk)
	f.Data.KEMCiphertext = ct
	clear(key)

	msg, err := message(f)
	if err != nil {
		return nil, err
	}
	if f.Signature, err = v.sk.Sign(nil, msg, &mldsa.Options{Context: sigCtx}); err != nil {
		return nil, err
	}
	return json.MarshalIndent(f, "", "  ")
}

// Verify checks the file's signature, and when pin is given, that it is
// the pinned vault; it needs no passphrase. It returns the fingerprint.
func Verify(raw []byte, pin string) (string, error) {
	f, err := parse(raw)
	if err != nil {
		return "", err
	}
	return verify(f, pin)
}

// Open checks the signature (and the pin), unlocks the identity with the
// passphrase and decrypts the secrets.
func Open(raw, passphrase []byte, pin string) (*Vault, error) {
	f, err := parse(raw)
	if err != nil {
		return nil, err
	}
	if _, err := verify(f, pin); err != nil {
		return nil, err
	}
	if f.KDF.Alg != "argon2id" || f.KDF.Time == 0 || f.KDF.MemoryKiB < 8*1024 || f.KDF.Threads == 0 || len(f.KDF.Salt) < 16 {
		return nil, errors.New("the vault's key derivation settings are not ones relix makes")
	}
	kek := stretch(passphrase, f.KDF)
	seeds, err := open(kek, f.Identity, idAAD, f.KEMPublic, f.SigPublic)
	if err != nil {
		clear(kek)
		return nil, ErrPassphrase
	}
	defer clear(seeds)
	if len(seeds) != kemSeed+sigSeed {
		return nil, errors.New("the vault's identity is the wrong size")
	}
	dk, err := mlkem.NewDecapsulationKey768(seeds[:kemSeed])
	if err != nil {
		return nil, err
	}
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seeds[kemSeed:])
	if err != nil {
		return nil, err
	}
	// The sealed keys must be the keys the file names.
	if subtle.ConstantTimeCompare(dk.EncapsulationKey().Bytes(), f.KEMPublic) != 1 || subtle.ConstantTimeCompare(sk.PublicKey().Bytes(), f.SigPublic) != 1 {
		return nil, ErrTampered
	}
	shared, err := dk.Decapsulate(f.Data.KEMCiphertext)
	if err != nil {
		return nil, ErrTampered
	}
	key, err := hkdf.Key(sha256.New, shared, f.Data.KEMCiphertext, dataInfo, 32)
	clear(shared)
	if err != nil {
		return nil, err
	}
	plain, err := open(key, f.Data, dataInfo, f.KEMPublic, f.SigPublic)
	clear(key)
	if err != nil {
		return nil, ErrTampered
	}
	defer clear(plain)
	v := &Vault{Secrets: map[string]Secret{}, kdf: f.KDF, kek: kek, dk: dk, sk: sk}
	if err := json.Unmarshal(plain, &v.Secrets); err != nil {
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

func parse(raw []byte) (file, error) {
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("not a relix vault: %w", err)
	}
	if f.Format != format || f.KEM != "ML-KEM-768" || f.Sig != "ML-DSA-65" {
		return f, fmt.Errorf("not a %s vault (format %q, %s, %s)", format, f.Format, f.KEM, f.Sig)
	}
	return f, nil
}

func verify(f file, pin string) (string, error) {
	fp := fingerprint(f.KEMPublic, f.SigPublic)
	if pin != "" && subtle.ConstantTimeCompare([]byte(pin), []byte(fp)) != 1 {
		return fp, ErrNotPinned
	}
	pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), f.SigPublic)
	if err != nil {
		return fp, ErrTampered
	}
	sig := f.Signature
	f.Signature = nil
	msg, err := message(f)
	if err != nil {
		return fp, err
	}
	if mldsa.Verify(pk, msg, sig, &mldsa.Options{Context: sigCtx}) != nil {
		return fp, ErrTampered
	}
	return fp, nil
}

// message is what the signature covers: everything but the signature.
func message(f file) ([]byte, error) {
	f.Signature = nil
	b, err := json.Marshal(f)
	return append([]byte(format+"\n"), b...), err
}

func fingerprint(ek, pk []byte) string {
	h := sha256.New()
	h.Write([]byte(format))
	h.Write(ek)
	h.Write(pk)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func stretch(passphrase []byte, k KDF) []byte {
	return argon2.IDKey(passphrase, k.Salt, k.Time, k.MemoryKiB, k.Threads, 32)
}

func seal(key, plain []byte, label string, ek, pk []byte) sealed {
	g := gcm(key)
	nonce := random(g.NonceSize())
	return sealed{Nonce: nonce, Sealed: g.Seal(nil, nonce, plain, aad(label, ek, pk))}
}

func open(key []byte, s sealed, label string, ek, pk []byte) ([]byte, error) {
	g := gcm(key)
	if len(s.Nonce) != g.NonceSize() {
		return nil, errors.New("bad nonce")
	}
	return g.Open(nil, s.Nonce, s.Sealed, aad(label, ek, pk))
}

func aad(label string, ek, pk []byte) []byte {
	return slices.Concat([]byte(label), ek, pk)
}

func gcm(key []byte) cipher.AEAD {
	b, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // keys here are always 32 bytes
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		panic(err)
	}
	return g
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}
