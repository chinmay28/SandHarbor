package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
)

// Writing a JSON file whose bulk is one very large base64 string.
//
// The vault file and the manifest backup are both a small envelope around a
// sealed index, and the sealed index is a base64 string that runs to tens of
// megabytes on a vault of tens of thousands of files. encoding/json reads
// every byte of such a string twice on the way out — once looking for
// characters to escape, once more through the indenter's state machine — and
// neither pass can find anything, because base64 has nothing to escape and
// nothing to indent. On a vault of 57,000 files those two passes were most of
// what an index write cost.
//
// A splicer encodes the envelope with a short stand-in where each large
// string goes and then puts the strings back, so the encoder only ever sees
// the envelope. What comes out is byte for byte what json.MarshalIndent would
// have written; splice_test.go holds it to that.

// spliceMin is the shortest string worth standing in for. Below it the two
// passes cost less than the bookkeeping does.
const spliceMin = 4 << 10

// splicer holds the strings set aside for one encoding. The zero value is
// ready to use, and one splicer serves one call to marshalIndent.
type splicer struct {
	prefix string
	held   []string
}

// hold returns what to put in the value being encoded in place of s: a
// stand-in the splicer will swap back, or s itself when it is short or holds
// anything the encoder would have had to escape — in which case the encoder
// is the one to write it.
func (sp *splicer) hold(s string) string {
	if len(s) < spliceMin || !writesAsItself(s) {
		return s
	}
	if sp.prefix == "" {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			// No stand-in that cannot collide, so no stand-in: the string
			// goes through the encoder as it always did.
			return s
		}
		// Random, so that nothing already in the value can be mistaken for
		// a stand-in, and plain hex, so that the encoder writes it as it is.
		sp.prefix = "sand-splice-" + hex.EncodeToString(nonce[:]) + "-"
	}
	sp.held = append(sp.held, s)
	return sp.prefix + strconv.Itoa(len(sp.held)-1)
}

// marshalIndent is json.MarshalIndent(v, "", "  ") for a value carrying the
// stand-ins hold returned, with every one of them swapped back.
func (sp *splicer) marshalIndent(v any) ([]byte, error) {
	small, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(sp.held) == 0 {
		return small, nil
	}

	size := len(small)
	for _, s := range sp.held {
		size += len(s)
	}
	out := make([]byte, 0, size)

	// One pass over the envelope: every stand-in is the prefix, a decimal
	// index and a closing quote, and the prefix appears nowhere else.
	prefix := []byte(sp.prefix)
	seen := 0
	for {
		at := bytes.Index(small, prefix)
		if at < 0 {
			break
		}
		digits := small[at+len(prefix):]
		end := bytes.IndexByte(digits, '"')
		if end < 0 {
			return nil, fmt.Errorf("encoding: a stand-in was cut short")
		}
		index, err := strconv.Atoi(string(digits[:end]))
		if err != nil || index < 0 || index >= len(sp.held) {
			return nil, fmt.Errorf("encoding: a stand-in names no string")
		}
		out = append(out, small[:at]...)
		out = append(out, sp.held[index]...)
		small = digits[end:]
		seen++
	}
	out = append(out, small...)

	// A stand-in the encoder never wrote is a string that would be missing
	// from the file, silently. hold is only ever asked about strings that are
	// then encoded, so this is a mistake in the caller rather than something
	// that happens — and it is the one mistake here worth refusing to write.
	if seen != len(sp.held) {
		return nil, fmt.Errorf("encoding: %d of %d large strings were left out", len(sp.held)-seen, len(sp.held))
	}
	return out, nil
}

// writesAsItself reports whether encoding/json writes s between quotes exactly
// as it stands: printable ASCII with none of the characters it escapes. Every
// base64 string does; the check is what makes the splicer safe to hand
// anything else.
func writesAsItself(s string) bool {
	for i := 0; i < len(s); i++ {
		if !plainJSONByte[s[i]] {
			return false
		}
	}
	return true
}

// plainJSONByte marks the bytes encoding/json copies into a string untouched:
// printable ASCII apart from the quote and the backslash, and apart from the
// three it escapes so that JSON can sit inside HTML.
var plainJSONByte = func() (table [256]bool) {
	for c := 0x20; c < 0x7f; c++ {
		table[c] = true
	}
	for _, c := range `"\<>&` {
		table[c] = false
	}
	return table
}()
