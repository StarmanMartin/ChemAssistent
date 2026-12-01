package keystore

import (
	"bytes"
	"crypto/aes"
	"testing"
)

func TestDHBothSidesDeriveTheSameKey(t *testing.T) {
	a, err := newDHKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newDHKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Public) != dhSize {
		t.Fatalf("public key %d bytes", len(a.Public))
	}
	ka, err := a.sessionKey(b.Public)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := b.sessionKey(a.Public)
	if err != nil {
		t.Fatal(err)
	}
	if len(ka) != 16 || !bytes.Equal(ka, kb) {
		t.Fatalf("keys differ: %x %x", ka, kb)
	}
	for _, bad := range [][]byte{nil, {0}, {1}, bytes.Repeat([]byte{0xff}, dhSize)} {
		if _, err := a.sessionKey(bad); err == nil {
			t.Fatalf("public key % x accepted", bad)
		}
	}
}

func TestSecretEncryptionRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 16)
	for _, plain := range []string{"", "p", "exactly16bytes!!", "pä ssß 日本語\n2nd line", string(bytes.Repeat([]byte("x"), 100))} {
		iv, ct, err := encryptSecret(key, []byte(plain))
		if err != nil {
			t.Fatal(err)
		}
		if len(iv) != aes.BlockSize || len(ct)%aes.BlockSize != 0 || len(ct) <= len(plain) {
			t.Fatalf("iv %d ct %d for %d bytes", len(iv), len(ct), len(plain))
		}
		got, err := decryptSecret(key, iv, ct)
		if err != nil || string(got) != plain {
			t.Fatalf("%q -> %q, %v", plain, got, err)
		}
	}
	iv, ct, _ := encryptSecret(key, []byte("secret"))
	if _, err := decryptSecret(bytes.Repeat([]byte{8}, 16), iv, ct); err == nil {
		// a wrong key may by chance give valid padding (1 in ~256); the value must differ then
		if got, _ := decryptSecret(bytes.Repeat([]byte{8}, 16), iv, ct); string(got) == "secret" {
			t.Fatal("decrypted with the wrong key")
		}
	}
	if _, err := decryptSecret(key, iv[:5], ct); err == nil {
		t.Fatal("short IV accepted")
	}
	if _, err := decryptSecret(key, iv, ct[:7]); err == nil {
		t.Fatal("short value accepted")
	}
}
