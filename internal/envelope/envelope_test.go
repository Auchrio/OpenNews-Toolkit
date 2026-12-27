package envelope

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// Vector generated independently with Python's cryptography package
// (PBKDF2-HMAC-SHA-256, 250000 iterations, AES-256-GCM, no AAD).
const (
	vectorPassphrase = "test-passphrase"
	vectorSalt       = "AAECAwQFBgcICQoLDA0ODw=="
	vectorIV         = "oKGio6Slpqeoqaqr"
	vectorPlaintext  = `{"title":"OpenNews test","body":"Hello, world."}`
	vectorCiphertext = "5cF/rLbF/TnKfyu4udtkhJDbh2/Qr3pluEEYoVG98hiNSBaPILrdm26KK9RE0DYg+lIbn7B14ioY4JHdBGFtbQ=="
	vectorImageCT    = "F7NFgs+jghGWPA+t8dxHgIDNinnMqGs0m6snVd4fvwchppVHfHycXw=="
)

func TestFixedVectorMatchesIndependentImplementation(t *testing.T) {
	salt, _ := base64.StdEncoding.DecodeString(vectorSalt)
	iv, _ := base64.StdEncoding.DecodeString(vectorIV)

	env, err := encryptWithSaltIV(vectorPassphrase, []byte(vectorPlaintext), "", salt, iv)
	if err != nil {
		t.Fatalf("encryptWithSaltIV: %v", err)
	}
	if env.Ciphertext != vectorCiphertext {
		t.Fatalf("ciphertext mismatch\n got: %s\nwant: %s", env.Ciphertext, vectorCiphertext)
	}
	if env.Format != EnvelopeFormat || env.Algorithm != EnvelopeAlgorithm || env.KDF != EnvelopeKDF || env.Iterations != EnvelopeIterations {
		t.Fatalf("unexpected envelope metadata: %+v", env)
	}
	if env.MediaType != "" {
		t.Fatalf("text envelope should omit mediaType, got %q", env.MediaType)
	}

	plain, err := Decrypt(vectorPassphrase, env)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if string(plain) != vectorPlaintext {
		t.Fatalf("plaintext mismatch: %q", plain)
	}

	imgEnv, err := encryptWithSaltIV(vectorPassphrase, []byte("\x89PNG\r\n\x1a\nfake-image-bytes"), "image/png", salt, iv)
	if err != nil {
		t.Fatalf("encrypt image: %v", err)
	}
	if imgEnv.Ciphertext != vectorImageCT {
		t.Fatalf("image ciphertext mismatch: %s", imgEnv.Ciphertext)
	}
	if imgEnv.MediaType != "image/png" {
		t.Fatalf("mediaType not preserved: %q", imgEnv.MediaType)
	}
}

func TestRoundTripTextAndBinary(t *testing.T) {
	tests := []struct {
		name      string
		plaintext []byte
		mediaType string
	}{
		{"markdown", []byte("# Title\n\nBody 📰\n"), ""},
		{"empty", []byte{}, ""},
		{"png", []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 3}, "image/png"},
		{"jpeg", bytes.Repeat([]byte{0xff, 0xd8, 0xff}, 100), "image/jpeg"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, err := Encrypt("a long passphrase", tc.plaintext, tc.mediaType)
			if err != nil {
				t.Fatalf("encrypt: %v", err)
			}
			if env.MediaType != tc.mediaType {
				t.Fatalf("mediaType = %q, want %q", env.MediaType, tc.mediaType)
			}
			got, err := Decrypt("a long passphrase", env)
			if err != nil {
				t.Fatalf("decrypt: %v", err)
			}
			if !bytes.Equal(got, tc.plaintext) {
				t.Fatalf("plaintext mismatch: got %x want %x", got, tc.plaintext)
			}
		})
	}
}

func TestEncryptUsesFreshSaltAndIV(t *testing.T) {
	a, err := Encrypt("passphrase", []byte("same"), "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Encrypt("passphrase", []byte("same"), "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Salt == b.Salt {
		t.Fatal("salt was reused")
	}
	if a.IV == b.IV {
		t.Fatal("IV was reused")
	}
	if a.Ciphertext == b.Ciphertext {
		t.Fatal("ciphertext was identical for fresh salt/IV")
	}
}

func TestWrongPassphraseFailsAuthentication(t *testing.T) {
	env, err := Encrypt("correct", []byte("secret"), "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Decrypt("wrong", env)
	if !errors.Is(err, ErrDecryption) {
		t.Fatalf("expected ErrDecryption, got %v", err)
	}
}

func TestDecryptRejectsEmptyPassphrase(t *testing.T) {
	env, err := Encrypt("correct", []byte("secret"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decrypt("", env); !errors.Is(err, ErrEmptyPassphrase) {
		t.Fatalf("expected ErrEmptyPassphrase, got %v", err)
	}
	if _, err := Encrypt("", []byte("x"), ""); !errors.Is(err, ErrEmptyPassphrase) {
		t.Fatalf("expected ErrEmptyPassphrase from Encrypt, got %v", err)
	}
}

func TestDecryptRejectsMalformedEnvelopes(t *testing.T) {
	valid, err := Encrypt("correct", []byte("secret"), "")
	if err != nil {
		t.Fatal(err)
	}
	shortSalt := base64.StdEncoding.EncodeToString(make([]byte, 15))
	shortIV := base64.StdEncoding.EncodeToString(make([]byte, 11))
	shortCT := base64.StdEncoding.EncodeToString(make([]byte, 15))

	tests := []struct {
		name   string
		mutate func(*Envelope)
	}{
		{"bad format", func(e *Envelope) { e.Format = "other" }},
		{"bad algorithm", func(e *Envelope) { e.Algorithm = "AES-CBC" }},
		{"bad kdf", func(e *Envelope) { e.KDF = "scrypt" }},
		{"bad iterations", func(e *Envelope) { e.Iterations = 249999 }},
		{"short salt", func(e *Envelope) { e.Salt = shortSalt }},
		{"short iv", func(e *Envelope) { e.IV = shortIV }},
		{"invalid salt base64", func(e *Envelope) { e.Salt = "***" }},
		{"invalid iv base64", func(e *Envelope) { e.IV = "***" }},
		{"invalid ciphertext base64", func(e *Envelope) { e.Ciphertext = "***" }},
		{"short ciphertext", func(e *Envelope) { e.Ciphertext = shortCT }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := *valid
			tc.mutate(&cp)
			_, err := Decrypt("correct", &cp)
			if !errors.Is(err, ErrInvalidEnvelope) {
				t.Fatalf("expected ErrInvalidEnvelope, got %v", err)
			}
		})
	}
}

func TestParseToleratesUTF8BOM(t *testing.T) {
	env, err := Encrypt("pass", []byte("hello bom"), "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := env.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	bom := append([]byte{0xEF, 0xBB, 0xBF}, raw...)
	if !IsEnvelope(bom) {
		t.Fatal("IsEnvelope should tolerate a UTF-8 BOM")
	}
	plain, _, err := ParseAndDecrypt("pass", bom)
	if err != nil || string(plain) != "hello bom" {
		t.Fatalf("ParseAndDecrypt with BOM: plain=%q err=%v", plain, err)
	}
}

func TestParseAndIsEnvelope(t *testing.T) {
	env, err := Encrypt("pass", []byte("hello"), "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := env.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !IsEnvelope(raw) {
		t.Fatal("IsEnvelope returned false for marshaled envelope")
	}
	if IsEnvelope([]byte(`{"source":{"title":"x"},"stories":[]}`)) {
		t.Fatal("IsEnvelope returned true for a plain manifest")
	}
	plain, parsed, err := ParseAndDecrypt("pass", raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "hello" {
		t.Fatalf("plaintext = %q", plain)
	}
	if parsed.MediaType != "" {
		t.Fatalf("mediaType = %q", parsed.MediaType)
	}
	if _, err := Parse([]byte("not json")); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("expected ErrInvalidEnvelope, got %v", err)
	}
	if strings.Contains(string(raw), "hello") {
		t.Fatal("envelope leaked plaintext")
	}
}
