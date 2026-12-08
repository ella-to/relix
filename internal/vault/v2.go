package vault

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"ella.to/crypto"
)

// relix-vault-2: ella.to/crypto, ML-KEM-1024 and ML-DSA-87.
//
//	{
//	  "format": "relix-vault-2",
//	  "kdf":       {"alg": "argon2id", "salt": …, "time": 3, "memory_kib": 65536, "threads": 4},
//	  "kem": "ML-KEM-1024", "sig": "ML-DSA-87",
//	  "public":    …   the vault's public key: ML-KEM-1024 and ML-DSA-87 (4161 bytes)
//	  "identity":  …   its private key (a 256-bit root) under the passphrase's key, AES-256-GCM
//	  "data":      …   the secrets, padded, encrypted to the public key
//	  "signature": …   ML-DSA-87 over all of the above
//	}
const (
	format2   = "relix-vault-2"
	dataAAD2  = "relix vault 2 data"
	idAAD2    = "relix vault 2 identity"
	kemName2  = crypto.KEMName
	sigName2  = crypto.SignatureName
	kekSize   = 32
	privSize2 = crypto.PrivateKeySize
)

// file2 is a relix-vault-2 file. Field order is fixed, so json.Marshal of
// it (with Signature empty) is the exact message signed.
type file2 struct {
	Format    string `json:"format"`
	KDF       KDF    `json:"kdf"`
	KEM       string `json:"kem"`
	Sig       string `json:"sig"`
	Public    []byte `json:"public"`
	Identity  []byte `json:"identity"`
	Data      []byte `json:"data"`
	Signature []byte `json:"signature,omitempty"`
}

func parse2(raw []byte) (file2, *crypto.PublicKey, error) {
	var f file2
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, nil, fmt.Errorf("not a relix vault: %w", err)
	}
	if f.Format != format2 || f.KEM != kemName2 || f.Sig != sigName2 {
		return f, nil, fmt.Errorf("not a %s vault (format %q, %s, %s)", format2, f.Format, f.KEM, f.Sig)
	}
	var pub crypto.PublicKey
	if err := pub.Decode(f.Public); err != nil {
		return f, nil, ErrTampered
	}
	return f, &pub, nil
}

func verify2(f file2, pub *crypto.PublicKey, pin string) (string, error) {
	fp := fingerprint2(f.Public)
	if pin != "" && subtle.ConstantTimeCompare([]byte(pin), []byte(fp)) != 1 {
		return fp, ErrNotPinned
	}
	msg, err := message2(f)
	if err != nil {
		return fp, err
	}
	if !pub.VerifyDetached(msg, f.Signature) {
		return fp, ErrTampered
	}
	return fp, nil
}

// open2 unlocks a verified relix-vault-2 file with the passphrase's key.
func open2(f file2, pub *crypto.PublicKey, kek []byte) (*Vault, error) {
	k := [kekSize]byte(kek)
	enc, err := crypto.Open(&k, f.Identity, slices.Concat([]byte(idAAD2), f.Public))
	if err != nil {
		return nil, ErrPassphrase
	}
	defer clear(enc)
	var priv crypto.PrivateKey
	if len(enc) != privSize2 || priv.Decode(enc) != nil {
		return nil, ErrTampered
	}
	// The sealed key must be the key the file names.
	if !priv.PublicKey().Equal(pub) {
		return nil, ErrTampered
	}
	padded, err := priv.Decrypt(f.Data, slices.Concat([]byte(dataAAD2), f.Public))
	if err != nil {
		return nil, ErrTampered
	}
	defer clear(padded)
	plain, err := crypto.Unpad(padded)
	if err != nil {
		return nil, ErrTampered
	}
	v := &Vault{Secrets: map[string]Secret{}, format: format2, kdf: f.KDF, kek: kek, key: &priv}
	if err := json.Unmarshal(plain, &v.Secrets); err != nil {
		return nil, err
	}
	return v, nil
}

// seal2 writes the vault as relix-vault-2: the secrets padded (so the
// file's size says little about them) and encrypted to a fresh
// ML-KEM-1024 key, the private key under the passphrase, all signed.
func (v *Vault) seal2() ([]byte, error) {
	pub := v.key.PublicKey()
	pubBytes, err := pub.Encode()
	if err != nil {
		return nil, err
	}
	f := file2{Format: format2, KDF: v.kdf, KEM: kemName2, Sig: sigName2, Public: pubBytes}

	enc, err := v.key.Encode()
	if err != nil {
		return nil, err
	}
	defer clear(enc)
	k := [kekSize]byte(v.kek)
	if f.Identity, err = crypto.Seal(&k, enc, slices.Concat([]byte(idAAD2), pubBytes)); err != nil {
		return nil, err
	}

	plain, err := json.Marshal(v.Secrets)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	padded := crypto.Pad(plain)
	defer clear(padded)
	if f.Data, err = pub.Encrypt(padded, slices.Concat([]byte(dataAAD2), pubBytes)); err != nil {
		return nil, err
	}

	msg, err := message2(f)
	if err != nil {
		return nil, err
	}
	f.Signature = v.key.SignDetached(msg)
	return json.MarshalIndent(f, "", "  ")
}

// message2 is what the signature covers: everything but the signature.
func message2(f file2) ([]byte, error) {
	f.Signature = nil
	b, err := json.Marshal(f)
	return append([]byte(format2+"\n"), b...), err
}

func fingerprint2(public []byte) string {
	h := sha256.New()
	h.Write([]byte(format2))
	h.Write(public)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
