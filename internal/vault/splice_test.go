package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// spliceDoc is a stand-in for the vault file: a small envelope around strings
// of any size, some of them nested and some of them repeated.
type spliceDoc struct {
	Version int      `json:"version"`
	Note    string   `json:"note,omitempty"`
	Main    sealed   `json:"main"`
	Others  []sealed `json:"others,omitempty"`
}

func randomBase64(t *testing.T, raw int) string {
	t.Helper()
	buf := make([]byte, raw)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// spliced encodes doc the way writeStore does: every ciphertext offered to
// the splicer, whatever its size.
func spliced(t *testing.T, doc spliceDoc) []byte {
	t.Helper()
	var sp splicer
	shadow := doc
	shadow.Main.Ciphertext = sp.hold(doc.Main.Ciphertext)
	shadow.Others = append([]sealed(nil), doc.Others...)
	for i := range shadow.Others {
		shadow.Others[i].Ciphertext = sp.hold(doc.Others[i].Ciphertext)
	}
	out, err := sp.marshalIndent(&shadow)
	if err != nil {
		t.Fatalf("marshalIndent: %v", err)
	}
	return out
}

func TestSplicerWritesWhatMarshalIndentWrites(t *testing.T) {
	big := randomBase64(t, 300<<10)
	cases := map[string]spliceDoc{
		"nothing large": {Version: 5, Main: sealed{Nonce: "n", Ciphertext: "short"}},
		"one large":     {Version: 5, Main: sealed{Nonce: "n", Ciphertext: big}},
		"several large, one of them twice": {
			Version: 5,
			Main:    sealed{Nonce: "n", Ciphertext: big},
			Others: []sealed{
				{Nonce: "a", Ciphertext: randomBase64(t, 64<<10)},
				{Nonce: "b", Ciphertext: "tiny"},
				{Nonce: "c", Ciphertext: big},
			},
		},
		"large at the threshold": {Main: sealed{Ciphertext: strings.Repeat("A", spliceMin)}},
		"just under it":          {Main: sealed{Ciphertext: strings.Repeat("A", spliceMin-1)}},
		"large, with something to escape": {
			Main:   sealed{Ciphertext: strings.Repeat("A", 8<<10) + `<"\&>` + "\né"},
			Others: []sealed{{Ciphertext: big}},
		},
		"large, and it looks like a stand-in": {
			Note: "sand-splice-00000000000000000000000000000000-0",
			Main: sealed{Ciphertext: "sand-splice-" + strings.Repeat("0", 8<<10) + "-0"},
		},
		"empty": {},
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			want, err := json.MarshalIndent(&doc, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got := spliced(t, doc)
			if !bytes.Equal(got, want) {
				t.Fatalf("spliced output differs from json.MarshalIndent (%d bytes against %d)", len(got), len(want))
			}
			var back spliceDoc
			if err := json.Unmarshal(got, &back); err != nil {
				t.Fatalf("the output does not parse: %v", err)
			}
			if back.Main.Ciphertext != doc.Main.Ciphertext {
				t.Fatal("the large string did not survive the round trip")
			}
		})
	}
}

func TestSplicerLeavesShortAndUnsafeStringsToTheEncoder(t *testing.T) {
	var sp splicer
	for _, s := range []string{
		"",
		"short",
		strings.Repeat("A", spliceMin-1),
		strings.Repeat("A", spliceMin) + `"`,
		strings.Repeat("A", spliceMin) + "<",
		strings.Repeat("A", spliceMin) + " ",
		strings.Repeat("A", spliceMin) + "\x7f",
	} {
		if got := sp.hold(s); got != s {
			t.Errorf("hold(%d bytes ending %q) returned a stand-in", len(s), s[max(len(s)-1, 0):])
		}
	}
	if len(sp.held) != 0 {
		t.Fatalf("held %d strings, want none", len(sp.held))
	}
}

func TestSplicerRefusesToDropAString(t *testing.T) {
	var sp splicer
	// Set aside, and then never encoded: the file would be written without it.
	_ = sp.hold(strings.Repeat("A", spliceMin))
	if _, err := sp.marshalIndent(&spliceDoc{Version: 1}); err == nil {
		t.Fatal("a held string that was never encoded should be an error, not a file without it")
	}
}

func TestSplicerStandInsDifferBetweenEncodings(t *testing.T) {
	var a, b splicer
	s := strings.Repeat("A", spliceMin)
	if a.hold(s) == b.hold(s) {
		t.Fatal("two encodings share a stand-in, so one could be mistaken for the other's")
	}
}

// BenchmarkStoreEncode is the cost the splicer exists to remove: the envelope
// of a vault file around a 64 MiB sealed index, the size 57,000 files come to.
func BenchmarkStoreEncode(b *testing.B) {
	raw := make([]byte, 48<<20)
	_, _ = rand.Read(raw)
	doc := spliceDoc{Version: 5, Main: sealed{Nonce: "n", Ciphertext: base64.StdEncoding.EncodeToString(raw)}}

	b.Run("MarshalIndent", func(b *testing.B) {
		b.SetBytes(int64(len(doc.Main.Ciphertext)))
		for i := 0; i < b.N; i++ {
			if _, err := json.MarshalIndent(&doc, "", "  "); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("splicer", func(b *testing.B) {
		b.SetBytes(int64(len(doc.Main.Ciphertext)))
		for i := 0; i < b.N; i++ {
			var sp splicer
			shadow := doc
			shadow.Main.Ciphertext = sp.hold(doc.Main.Ciphertext)
			if _, err := sp.marshalIndent(&shadow); err != nil {
				b.Fatal(err)
			}
		}
	})
}
