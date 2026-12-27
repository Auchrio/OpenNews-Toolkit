// Package envelope implements the OpenNews opennews-aes-gcm-v1 encrypted
// envelope used by the OpenNews reader.
package envelope

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"golang.org/x/crypto/pbkdf2"
)

const (
	EnvelopeFormat     = "opennews-aes-gcm-v1"
	EnvelopeAlgorithm  = "AES-GCM"
	EnvelopeKDF        = "PBKDF2"
	EnvelopeIterations = 250000
	SaltSize           = 16
	IVSize             = 12
	KeySize            = 32
)

var (
	// ErrInvalidEnvelope indicates an envelope that is malformed or does not
	// use the fixed opennews-aes-gcm-v1 parameters.
	ErrInvalidEnvelope = errors.New("invalid envelope")
	// ErrDecryption indicates GCM authentication failed, normally because the
	// passphrase is wrong or the ciphertext was modified.
	ErrDecryption = errors.New("decryption failed: wrong passphrase or corrupted ciphertext")
	// ErrEmptyPassphrase indicates an empty passphrase was supplied.
	ErrEmptyPassphrase = errors.New("passphrase must not be empty")
)

// Envelope is the JSON representation expected by the OpenNews reader.
type Envelope struct {
	Format     string `json:"format"`
	Algorithm  string `json:"algorithm"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	IV         string `json:"iv"`
	Ciphertext string `json:"ciphertext"`
	MediaType  string `json:"mediaType,omitempty"`
}

// deriveKey derives the 32-byte AES key with PBKDF2-HMAC-SHA-256.
func deriveKey(passphrase string, salt []byte) ([]byte, error) {
	if len(salt) != SaltSize {
		return nil, fmt.Errorf("%w: salt must be %d bytes, got %d", ErrInvalidEnvelope, SaltSize, len(salt))
	}
	return pbkdf2.Key([]byte(passphrase), salt, EnvelopeIterations, KeySize, sha256.New), nil
}

// Encrypt encrypts plaintext with a fresh random salt and IV.
func Encrypt(passphrase string, plaintext []byte, mediaType string) (*Envelope, error) {
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	salt := make([]byte, SaltSize)
	iv := make([]byte, IVSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("generate iv: %w", err)
	}
	return encryptWithSaltIV(passphrase, plaintext, mediaType, salt, iv)
}

// encryptWithSaltIV is used by package tests for deterministic vectors.
func encryptWithSaltIV(passphrase string, plaintext []byte, mediaType string, salt, iv []byte) (*Envelope, error) {
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	if len(salt) != SaltSize {
		return nil, fmt.Errorf("%w: salt must be %d bytes", ErrInvalidEnvelope, SaltSize)
	}
	if len(iv) != IVSize {
		return nil, fmt.Errorf("%w: iv must be %d bytes", ErrInvalidEnvelope, IVSize)
	}

	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return nil, err
	}
	defer zero(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}
	ciphertext := gcm.Seal(nil, iv, plaintext, nil)
	return &Envelope{
		Format:     EnvelopeFormat,
		Algorithm:  EnvelopeAlgorithm,
		KDF:        EnvelopeKDF,
		Iterations: EnvelopeIterations,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		IV:         base64.StdEncoding.EncodeToString(iv),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
		MediaType:  mediaType,
	}, nil
}

// Validate checks every fixed envelope field and the decoded field lengths.
func (e *Envelope) Validate() error {
	if e == nil {
		return fmt.Errorf("%w: nil envelope", ErrInvalidEnvelope)
	}
	if e.Format != EnvelopeFormat {
		return fmt.Errorf("%w: unsupported format %q", ErrInvalidEnvelope, e.Format)
	}
	if e.Algorithm != EnvelopeAlgorithm {
		return fmt.Errorf("%w: unsupported algorithm %q", ErrInvalidEnvelope, e.Algorithm)
	}
	if e.KDF != EnvelopeKDF {
		return fmt.Errorf("%w: unsupported kdf %q", ErrInvalidEnvelope, e.KDF)
	}
	if e.Iterations != EnvelopeIterations {
		return fmt.Errorf("%w: iterations must be %d, got %d", ErrInvalidEnvelope, EnvelopeIterations, e.Iterations)
	}
	if _, err := decodeFixed(e.Salt, SaltSize, "salt"); err != nil {
		return err
	}
	if _, err := decodeFixed(e.IV, IVSize, "iv"); err != nil {
		return err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(e.Ciphertext)
	if err != nil {
		return fmt.Errorf("%w: ciphertext is not valid base64: %v", ErrInvalidEnvelope, err)
	}
	if len(ciphertext) < 16 {
		return fmt.Errorf("%w: ciphertext is too short for a GCM tag", ErrInvalidEnvelope)
	}
	return nil
}

func decodeFixed(value string, want int, field string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is not valid base64: %v", ErrInvalidEnvelope, field, err)
	}
	if len(b) != want {
		return nil, fmt.Errorf("%w: %s must be %d bytes, got %d", ErrInvalidEnvelope, field, want, len(b))
	}
	return b, nil
}

// Decrypt validates and decrypts an envelope. Malformed envelopes return an
// error wrapping ErrInvalidEnvelope; authentication failures return an error
// wrapping ErrDecryption.
func Decrypt(passphrase string, e *Envelope) ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	salt, err := base64.StdEncoding.DecodeString(e.Salt)
	if err != nil {
		return nil, fmt.Errorf("%w: salt is not valid base64: %v", ErrInvalidEnvelope, err)
	}
	iv, err := base64.StdEncoding.DecodeString(e.IV)
	if err != nil {
		return nil, fmt.Errorf("%w: iv is not valid base64: %v", ErrInvalidEnvelope, err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(e.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: ciphertext is not valid base64: %v", ErrInvalidEnvelope, err)
	}

	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return nil, err
	}
	defer zero(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}
	plaintext, err := gcm.Open(nil, iv, ciphertext, nil)
	if err != nil {
		return nil, ErrDecryption
	}
	return plaintext, nil
}

// Parse strictly decodes a JSON envelope document. It does not validate the
// cryptographic fields; call Validate or Decrypt for that.
func Parse(data []byte) (*Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}), &e); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	return &e, nil
}

// ParseAndDecrypt parses and decrypts an envelope document.
func ParseAndDecrypt(passphrase string, data []byte) ([]byte, *Envelope, error) {
	e, err := Parse(data)
	if err != nil {
		return nil, nil, err
	}
	plaintext, err := Decrypt(passphrase, e)
	if err != nil {
		return nil, e, err
	}
	return plaintext, e, nil
}

// Marshal encodes the envelope as indented JSON with a trailing newline.
func (e *Envelope) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// IsEnvelope reports whether data looks like an OpenNews envelope. Invalid
// envelopes with the expected format marker are still recognized so callers
// can report a useful error.
func IsEnvelope(data []byte) bool {
	var probe struct {
		Format     *string `json:"format"`
		Ciphertext *string `json:"ciphertext"`
		Salt       *string `json:"salt"`
		IV         *string `json:"iv"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}), &probe); err != nil {
		return false
	}
	if probe.Format != nil && *probe.Format == EnvelopeFormat {
		return true
	}
	return probe.Ciphertext != nil && probe.Salt != nil && probe.IV != nil
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
