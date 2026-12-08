package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// relix-vault-1: ML-KEM-768 and ML-DSA-65 from Go's standard library,
// built by hand. Vaults made before relix-vault-2 still open, and stay in
// this format until `relix vault upgrade`:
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
const (
	format1   = "relix-vault-1"
	sigCtx1   = "relix vault 1" // ML-DSA-65 context string
	dataInfo1 = "relix vault 1 data key"
	idAAD1    = "relix vault 1 identity"
	kemSeed1  = mlkem.SeedSize // 64
	sigSeed1  = mldsa.PrivateKeySize
)

type sealed struct {
	KEMCiphertext []byte `json:"kem_ciphertext,omitempty"`
	Nonce         []byte `json:"nonce"`
	Sealed        []byte `json:"sealed"`
}

// file1 is a relix-vault-1 file. Field order is fixed, so json.Marshal of
// it (with Signature empty) is the exact message signed.
type file1 struct {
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

// v1 is a relix-vault-1 vault's private keys.
type v1 struct {
	dk *mlkem.DecapsulationKey768
	sk *mldsa.PrivateKey
}

func parse1(raw []byte) (file1, error) {
	var f file1
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("not a relix vault: %w", err)
	}
	if f.Format != format1 || f.KEM != "ML-KEM-768" || f.Sig != "ML-DSA-65" {
		return f, fmt.Errorf("not a %s vault (format %q, %s, %s)", format1, f.Format, f.KEM, f.Sig)
	}
	return f, nil
}

func verify1(f file1, pin string) (string, error) {
	fp := fingerprint1(f.KEMPublic, f.SigPublic)
	if pin != "" && subtle.ConstantTimeCompare([]byte(pin), []byte(fp)) != 1 {
		return fp, ErrNotPinned
	}
	pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), f.SigPublic)
	if err != nil {
		return fp, ErrTampered
	}
	sig := f.Signature
	msg, err := message1(f)
	if err != nil {
		return fp, err
	}
	if mldsa.Verify(pk, msg, sig, &mldsa.Options{Context: sigCtx1}) != nil {
		return fp, ErrTampered
	}
	return fp, nil
}

// open1 unlocks a verified relix-vault-1 file with the passphrase's key.
func open1(f file1, kek []byte) (*Vault, error) {
	seeds, err := open(kek, f.Identity, idAAD1, f.KEMPublic, f.SigPublic)
	if err != nil {
		return nil, ErrPassphrase
	}
	defer clear(seeds)
	if len(seeds) != kemSeed1+sigSeed1 {
		return nil, errors.New("the vault's identity is the wrong size")
	}
	dk, err := mlkem.NewDecapsulationKey768(seeds[:kemSeed1])
	if err != nil {
		return nil, err
	}
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seeds[kemSeed1:])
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
	key, err := hkdf.Key(sha256.New, shared, f.Data.KEMCiphertext, dataInfo1, 32)
	clear(shared)
	if err != nil {
		return nil, err
	}
	plain, err := open(key, f.Data, dataInfo1, f.KEMPublic, f.SigPublic)
	clear(key)
	if err != nil {
		return nil, ErrTampered
	}
	defer clear(plain)
	v := &Vault{Secrets: map[string]Secret{}, format: format1, kdf: f.KDF, kek: kek, v1: &v1{dk: dk, sk: sk}}
	if err := json.Unmarshal(plain, &v.Secrets); err != nil {
		return nil, err
	}
	return v, nil
}

// seal1 writes the vault as relix-vault-1.
func (v *Vault) seal1() ([]byte, error) {
	k := v.v1
	ek, pk := k.dk.EncapsulationKey().Bytes(), k.sk.PublicKey().Bytes()
	f := file1{Format: format1, KDF: v.kdf, KEM: "ML-KEM-768", KEMPublic: ek, Sig: "ML-DSA-65", SigPublic: pk}

	seeds := append(k.dk.Bytes(), k.sk.Bytes()...)
	defer clear(seeds)
	f.Identity = seal(v.kek, seeds, idAAD1, ek, pk)

	plain, err := json.Marshal(v.Secrets)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	shared, ct := k.dk.EncapsulationKey().Encapsulate()
	key, err := hkdf.Key(sha256.New, shared, ct, dataInfo1, 32)
	clear(shared)
	if err != nil {
		return nil, err
	}
	f.Data = seal(key, plain, dataInfo1, ek, pk)
	f.Data.KEMCiphertext = ct
	clear(key)

	msg, err := message1(f)
	if err != nil {
		return nil, err
	}
	if f.Signature, err = k.sk.Sign(nil, msg, &mldsa.Options{Context: sigCtx1}); err != nil {
		return nil, err
	}
	return json.MarshalIndent(f, "", "  ")
}

// message1 is what the signature covers: everything but the signature.
func message1(f file1) ([]byte, error) {
	f.Signature = nil
	b, err := json.Marshal(f)
	return append([]byte(format1+"\n"), b...), err
}

func fingerprint1(ek, pk []byte) string {
	h := sha256.New()
	h.Write([]byte(format1))
	h.Write(ek)
	h.Write(pk)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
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
