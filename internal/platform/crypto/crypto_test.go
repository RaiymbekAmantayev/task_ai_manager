package crypto

import (
	"bytes"
	"testing"
)

func TestCanonicalJSONIsDeterministic(t *testing.T) {
	a := map[string]any{"b": 1, "a": []any{"x", map[string]any{"z": true, "y": "<&>"}}}
	b := map[string]any{"a": []any{"x", map[string]any{"y": "<&>", "z": true}}, "b": 1}
	ca, err := CanonicalJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := CanonicalJSON(b)
	if !bytes.Equal(ca, cb) {
		t.Fatalf("not deterministic:\n%s\n%s", ca, cb)
	}
	want := `{"a":["x",{"y":"<&>","z":true}],"b":1}`
	if string(ca) != want {
		t.Fatalf("got %s want %s", ca, want)
	}
}

func TestCanonicalHashChangesWithContent(t *testing.T) {
	h1, _, _ := CanonicalHash(map[string]any{"text": "версия 1"})
	h2, _, _ := CanonicalHash(map[string]any{"text": "версия 2"})
	if bytes.Equal(h1, h2) {
		t.Fatal("hash must change when content changes")
	}
}

func TestCipherRoundTripAndAAD(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	c, err := NewCipher(key, "k1")
	if err != nil {
		t.Fatal(err)
	}
	ct, nonce, err := c.Encrypt([]byte("oauth-token"), []byte("EXTERNAL_CONNECTION|1"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := c.Decrypt(ct, nonce, []byte("EXTERNAL_CONNECTION|1"), "k1")
	if err != nil || string(pt) != "oauth-token" {
		t.Fatalf("roundtrip failed: %v %q", err, pt)
	}
	if _, err := c.Decrypt(ct, nonce, []byte("EXTERNAL_CONNECTION|2"), "k1"); err == nil {
		t.Fatal("decrypt with different AAD must fail")
	}
	if _, err := c.Decrypt(ct, nonce, []byte("EXTERNAL_CONNECTION|1"), "k2"); err == nil {
		t.Fatal("decrypt with unknown key id must fail")
	}
}

func TestRandomDigits(t *testing.T) {
	d := RandomDigits(6)
	if len(d) != 6 {
		t.Fatalf("len %d", len(d))
	}
	for _, r := range d {
		if r < '0' || r > '9' {
			t.Fatalf("non digit %q", d)
		}
	}
}
