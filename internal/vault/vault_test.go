package vault

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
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
	if v.Format() != Current || !strings.Contains(string(raw), `"kem": "ML-KEM-1024"`) || !strings.Contains(string(raw), `"sig": "ML-DSA-87"`) {
		t.Fatalf("a new vault is %s:\n%.300s", v.Format(), raw)
	}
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

// The secrets are padded: one secret more or less doesn't change the size.
func TestPadded(t *testing.T) {
	v, raw := sealedVault(t)
	v.Set("android.signing.key_password", []byte("another"))
	more, _ := v.Seal()
	var a, b file2
	json.Unmarshal(raw, &a)
	json.Unmarshal(more, &b)
	if len(a.Data) != len(b.Data) {
		t.Fatalf("data sizes %d and %d", len(a.Data), len(b.Data))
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
	for _, field := range []string{"public", "salt", "identity", "data", "signature", "kem"} {
		var f file2
		json.Unmarshal(raw, &f)
		switch field {
		case "public":
			f.Public[10] ^= 1
		case "salt":
			f.KDF.Salt[0] ^= 1
		case "identity":
			f.Identity[0] ^= 1
		case "data":
			f.Data[0] ^= 1
		case "signature":
			f.Signature[0] ^= 1
		case "kem":
			f.KEM = "ML-KEM-768"
		}
		bad, _ := json.Marshal(f)
		if _, err := Open(bad, phrase, ""); err == nil {
			t.Errorf("%s changed: opened", field)
		} else if field != "kem" && !errors.Is(err, ErrTampered) {
			t.Errorf("%s changed: %v", field, err)
		}
	}
	// A whole other vault, validly signed by other keys, is not the pinned one.
	_, other := sealedVault(t)
	if _, err := Open(other, phrase, v.Fingerprint()); !errors.Is(err, ErrNotPinned) {
		t.Fatalf("a swapped vault: %v", err)
	}
	// Data moved from one vault into another doesn't open, even validly
	// re-signed by the vault's own key: it was encrypted to the other key,
	// and bound to it.
	var a, b file2
	json.Unmarshal(raw, &a)
	json.Unmarshal(other, &b)
	a.Data = b.Data
	msg, _ := message2(a)
	a.Signature = v.key.SignDetached(msg)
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

// A vault made by relix before relix-vault-2 (testdata, written by that
// code) opens, keeps its format when saved, and moves on with Upgrade:
// same secrets and passphrase, a new key to pin.
func TestVault1(t *testing.T) {
	raw, err := os.ReadFile("testdata/relix-vault-1.json")
	if err != nil {
		t.Fatal(err)
	}
	pinB, _ := os.ReadFile("testdata/relix-vault-1.fingerprint")
	pin := string(pinB)

	if f, _ := FormatOf(raw); f != "relix-vault-1" {
		t.Fatalf("format %q", f)
	}
	if fp, err := Verify(raw, pin); err != nil || fp != pin {
		t.Fatalf("verify: %v %s", err, fp)
	}
	if _, err := Open(raw, []byte("wrong horse battery staple"), pin); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("a wrong passphrase: %v", err)
	}
	v, err := Open(raw, phrase, pin)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := v.Get("android.signing.password"); string(p) != "s3cret" || v.Format() != "relix-vault-1" || v.Fingerprint() != pin {
		t.Fatalf("%q %s %s", p, v.Format(), v.Fingerprint())
	}

	// saved, it stays relix-vault-1 with the same pin
	v.Set("android.play.service_account", []byte("{}"))
	same, err := v.Seal()
	if err != nil {
		t.Fatal(err)
	}
	if v2, err := Open(same, phrase, pin); err != nil || len(v2.Names()) != 3 || v2.Format() != "relix-vault-1" {
		t.Fatalf("saved v1: %v", err)
	}

	// upgraded
	if did, err := v.Upgrade(); !did || err != nil {
		t.Fatalf("upgrade: %v %v", did, err)
	}
	if did, _ := v.Upgrade(); did {
		t.Fatal("a second upgrade did something")
	}
	newPin := v.Fingerprint()
	if newPin == pin {
		t.Fatal("the upgraded vault has the old fingerprint")
	}
	up, err := v.Seal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(up, phrase, pin); !errors.Is(err, ErrNotPinned) {
		t.Fatalf("the old pin: %v", err)
	}
	got, err := Open(up, phrase, newPin)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := got.Get("android.signing.password"); string(p) != "s3cret" || len(got.Names()) != 3 || got.Format() != Current {
		t.Fatalf("upgraded: %q %v %s", p, got.Names(), got.Format())
	}
}

func TestUnknownFormat(t *testing.T) {
	if _, err := Open([]byte(`{"format":"relix-vault-9"}`), phrase, ""); err == nil || !strings.Contains(err.Error(), "newer relix") {
		t.Fatalf("%v", err)
	}
}
