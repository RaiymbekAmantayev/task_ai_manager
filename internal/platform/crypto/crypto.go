// Package crypto provides random tokens, hashing, canonical JSON and AES-GCM secret encryption.
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// RandomToken returns a URL-safe random token with n bytes of entropy.
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// RandomDigits returns an n-digit numeric code.
func RandomDigits(n int) string {
	const digits = "0123456789"
	out := make([]byte, n)
	for i := range out {
		v, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			panic(err)
		}
		out[i] = digits[v.Int64()]
	}
	return string(out)
}

// RandomID returns a short base62 identifier (used for Telegram callback data).
func RandomID(n int) string {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	out := make([]byte, n)
	for i := range out {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		out[i] = alphabet[v.Int64()]
	}
	return string(out)
}

// HashToken returns SHA-256 of a secret token (tokens are stored only as hashes).
func HashToken(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func SHA256(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

func Hex(b []byte) string { return hex.EncodeToString(b) }

// EqualHash compares two hashes in constant time.
func EqualHash(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 }

// CanonicalJSON returns a deterministic JSON encoding: object keys sorted, no insignificant
// whitespace, no HTML escaping, strings NFC-normalized, numbers preserved as written.
func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	generic = normalize(generic)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[norm.NFC.String(k)] = normalize(val)
		}
		return out
	case []any:
		for i := range t {
			t[i] = normalize(t[i])
		}
		return t
	case string:
		if utf8.ValidString(t) {
			return norm.NFC.String(t)
		}
		return t
	default:
		return v
	}
}

// CanonicalHash returns SHA-256 of the canonical JSON of v.
func CanonicalHash(v any) ([]byte, []byte, error) {
	b, err := CanonicalJSON(v)
	if err != nil {
		return nil, nil, err
	}
	return SHA256(b), b, nil
}

// Cipher encrypts secrets with AES-256-GCM. AAD binds a ciphertext to its owner record.
type Cipher struct {
	keyID string
	aead  cipher.AEAD
}

func NewCipher(key []byte, keyID string) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("encryption key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{keyID: keyID, aead: aead}, nil
}

func (c *Cipher) KeyID() string { return c.keyID }

func (c *Cipher) Encrypt(plaintext, aad []byte) (ciphertext, nonce []byte, err error) {
	nonce = make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return c.aead.Seal(nil, nonce, plaintext, aad), nonce, nil
}

func (c *Cipher) Decrypt(ciphertext, nonce, aad []byte, keyID string) ([]byte, error) {
	if keyID != c.keyID {
		return nil, fmt.Errorf("secret encrypted with unknown key id %q", keyID)
	}
	return c.aead.Open(nil, nonce, ciphertext, aad)
}
