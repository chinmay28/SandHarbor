package crypto

import (
	"bytes"
	"testing"
)

// DecryptInPlace is Decrypt without the second buffer. Same answers, same
// refusals; the one difference is that it destroys what it was given.

func TestDecryptInPlace_MatchesDecrypt(t *testing.T) {
	key, nonce := makeTestKey(t), makeTestNonce(t)
	aad := []byte("the header this payload belongs to")

	for _, size := range []int{0, 1, 15, 16, 17, 4096, 1 << 20} {
		plaintext := bytes.Repeat([]byte{0xA5}, size)
		ciphertext, err := Encrypt(key, nonce, plaintext, aad)
		if err != nil {
			t.Fatalf("Encrypt %d bytes: %v", size, err)
		}

		want, err := Decrypt(key, nonce, bytes.Clone(ciphertext), aad)
		if err != nil {
			t.Fatalf("Decrypt %d bytes: %v", size, err)
		}
		got, err := DecryptInPlace(key, nonce, ciphertext, aad)
		if err != nil {
			t.Fatalf("DecryptInPlace %d bytes: %v", size, err)
		}
		if !bytes.Equal(got, want) || !bytes.Equal(got, plaintext) {
			t.Errorf("%d bytes: DecryptInPlace disagrees with Decrypt", size)
		}
	}
}

// The point of it: the plaintext is written over the ciphertext, not beside it.
func TestDecryptInPlace_ReusesTheBuffer(t *testing.T) {
	key, nonce := makeTestKey(t), makeTestNonce(t)
	plaintext := bytes.Repeat([]byte("half a film "), 1000)
	ciphertext, err := Encrypt(key, nonce, plaintext, nil)
	if err != nil {
		t.Fatal(err)
	}

	got, err := DecryptInPlace(key, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("DecryptInPlace: %v", err)
	}
	if &got[0] != &ciphertext[0] {
		t.Error("the plaintext is in a buffer of its own; it should alias the ciphertext")
	}
	if len(got) != len(plaintext) {
		t.Errorf("plaintext is %d bytes, want %d", len(got), len(plaintext))
	}
}

func TestDecryptInPlace_RefusesWhatDecryptRefuses(t *testing.T) {
	key, nonce := makeTestKey(t), makeTestNonce(t)
	aad := []byte("header")
	sealed, err := Encrypt(key, nonce, []byte("authenticated or nothing"), aad)
	if err != nil {
		t.Fatal(err)
	}

	otherKey := bytes.Repeat([]byte{0x77}, 32)
	otherNonce := bytes.Repeat([]byte{0x01}, NonceSize)
	flipped := bytes.Clone(sealed)
	flipped[0] ^= 1
	badTag := bytes.Clone(sealed)
	badTag[len(badTag)-1] ^= 1

	cases := map[string]struct {
		key, nonce, ciphertext, aad []byte
	}{
		"wrong key":            {otherKey, nonce, bytes.Clone(sealed), aad},
		"wrong nonce":          {key, otherNonce, bytes.Clone(sealed), aad},
		"wrong header":         {key, nonce, bytes.Clone(sealed), []byte("another header")},
		"no header":            {key, nonce, bytes.Clone(sealed), nil},
		"tampered ciphertext":  {key, nonce, flipped, aad},
		"tampered tag":         {key, nonce, badTag, aad},
		"truncated ciphertext": {key, nonce, bytes.Clone(sealed)[:len(sealed)-1], aad},
		"shorter than a tag":   {key, nonce, []byte{1, 2, 3}, aad},
		"short key":            {key[:16], nonce, bytes.Clone(sealed), aad},
		"short nonce":          {key, nonce[:8], bytes.Clone(sealed), aad},
	}
	for name, c := range cases {
		if got, err := DecryptInPlace(c.key, c.nonce, c.ciphertext, c.aad); err == nil {
			t.Errorf("%s: decrypted to %q", name, got)
		}
	}
}

// A recovery kit is sealed under more work than a vault password, never less:
// it is opened once in years, and may be protected by a password somebody chose.
func TestKitArgon2ParamsAreHarderThanTheVaults(t *testing.T) {
	vault, kit := DefaultArgon2Params(), KitArgon2Params()
	if kit.Memory < 8*vault.Memory {
		t.Errorf("a kit costs %d KiB of memory, want at least eight times the vault's %d", kit.Memory, vault.Memory)
	}
	if kit.Time < vault.Time {
		t.Errorf("a kit takes %d passes, fewer than the vault's %d", kit.Time, vault.Time)
	}
	if kit.KeyLen != 32 {
		t.Errorf("a kit's key is %d bytes, want 32 for AES-256", kit.KeyLen)
	}
	if kit.SaltLen < 16 {
		t.Errorf("a kit's salt is %d bytes, want at least 16", kit.SaltLen)
	}
}
