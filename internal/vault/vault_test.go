package vault

import (
	"crypto/mldsa"
	"encoding/json"
	"errors"
	"testing"
)

var phrase = []byte("correct horse battery staple")

func sealedVault(t *testing.T) (*Vault, []byte) {
	t.Helper()
	v, err := New(phrase)
	if err != nil {
		t.Fatal(err)
	}
	v.Set("android.signing.password", []byte("s3cret"))
	v.Set("ios.api.key", []byte("-----BEGIN PRIVATE KEY-----\n..."))
	raw, err := v.Seal()
	if err != nil {
		t.Fatal(err)
	}
	return v, raw
}

func TestRoundTrip(t *testing.T) {
	v, raw := sealedVault(t)
	got, err := Open(raw, phrase, v.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := got.Get("android.signing.password"); string(p) != "s3cret" || len(got.Names()) != 2 {
		t.Fatalf("%v %q", got.Names(), p)
	}
	// Sealing again is a new encapsulation: different bytes, same secrets.
	again, _ := got.Seal()
	if string(again) == string(raw) {
		t.Fatal("two seals are identical")
	}
	if fp, err := Verify(again, v.Fingerprint()); err != nil || fp != v.Fingerprint() {
		t.Fatalf("%v %s", err, fp)
	}
}

func TestWrongPassphrase(t *testing.T) {
	v, raw := sealedVault(t)
	if _, err := Open(raw, []byte("wrong horse battery staple"), v.Fingerprint()); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("%v", err)
	}
	if _, err := New([]byte("short")); !errors.Is(err, ErrWeak) {
		t.Fatal("a short passphrase was taken")
	}
}

// Any change to any field fails the signature, before decryption.
func TestTampering(t *testing.T) {
	v, raw := sealedVault(t)
	for _, field := range []string{"kem_public", "sig_public", "salt", "identity", "data", "signature"} {
		var f file
		json.Unmarshal(raw, &f)
		switch field {
		case "kem_public":
			f.KEMPublic[10] ^= 1
		case "sig_public":
			f.SigPublic[10] ^= 1
		case "salt":
			f.KDF.Salt[0] ^= 1
		case "identity":
			f.Identity.Sealed[0] ^= 1
		case "data":
			f.Data.Sealed[0] ^= 1
		case "signature":
			f.Signature[0] ^= 1
		}
		bad, _ := json.Marshal(f)
		if _, err := Open(bad, phrase, ""); !errors.Is(err, ErrTampered) {
			t.Errorf("%s changed: %v", field, err)
		}
	}
	// A whole other vault, validly signed by other keys, is not the pinned one.
	_, other := sealedVault(t)
	if _, err := Open(other, phrase, v.Fingerprint()); !errors.Is(err, ErrNotPinned) {
		t.Fatalf("a swapped vault: %v", err)
	}
	// Data moved from one vault into another doesn't open, even validly
	// re-signed by the vault's own key: ML-KEM's implicit rejection gives a
	// wrong data key, and AES-GCM refuses.
	var a, b file
	json.Unmarshal(raw, &a)
	json.Unmarshal(other, &b)
	a.Data = b.Data
	msg, _ := message(a)
	a.Signature, _ = v.sk.Sign(nil, msg, &mldsa.Options{Context: sigCtx})
	spliced, _ := json.Marshal(a)
	if _, err := Verify(spliced, v.Fingerprint()); err != nil {
		t.Fatalf("the re-signed vault should verify: %v", err)
	}
	if _, err := Open(spliced, phrase, v.Fingerprint()); !errors.Is(err, ErrTampered) {
		t.Fatalf("another vault's data: %v", err)
	}
}

func TestChangePassphrase(t *testing.T) {
	v, raw := sealedVault(t)
	u, err := Open(raw, phrase, "")
	if err != nil {
		t.Fatal(err)
	}
	newPhrase := []byte("a different long passphrase")
	if err := u.ChangePassphrase(newPhrase); err != nil {
		t.Fatal(err)
	}
	raw2, _ := u.Seal()
	if _, err := Open(raw2, phrase, ""); !errors.Is(err, ErrPassphrase) {
		t.Fatal("the old passphrase still opens it")
	}
	if got, err := Open(raw2, newPhrase, v.Fingerprint()); err != nil || len(got.Names()) != 2 {
		t.Fatalf("%v", err)
	}
}
