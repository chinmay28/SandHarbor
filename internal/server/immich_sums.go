package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chinmay28/SandHarbor/internal/gallery"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Immich's phone app decides whether a picture on the phone is already
// stored by comparing SHA-1s: the phone's own, and the one the server gave
// it for each asset. A vault's checksum is a SHA-256, and the one cannot be
// had from the other, so the SHA-1 of a picture is written down whenever the
// server has the picture's bytes in hand anyway — as an upload arrives, by
// whichever door, and when a file is read whole to draw it.
//
// They are kept in the vault, beside the gallery's own document, in
// <home>/.sand-gallery/immich/: small files of "sha256 sha1" lines, a new
// one for each batch so that recording a picture never rewrites the record
// of the rest, folded into one when there are many. A SHA-1 that is lost —
// the server stopped before its batch was written — costs one thing: the
// phone sends that picture once more, it is found to be held, and its SHA-1
// is written down then.

const (
	// sumsDir is the folder under the gallery's own that holds them.
	sumsDir = "immich"
	// sumsPrefix and sumsSuffix name a batch: sums-<time>.txt.
	sumsPrefix, sumsSuffix = "sums-", ".txt"
	// sumsDelay is how long a new SHA-1 waits for company before its batch
	// is written.
	sumsDelay = 15 * time.Second
	// sumsFold is how many batches there may be before they are folded.
	sumsFold = 32
)

// sumBook is the SHA-1s known, by SHA-256.
type sumBook struct {
	mu sync.Mutex
	// home is the gallery home the book was read from; a book is read again
	// if the gallery moves.
	home   string
	loaded bool
	sha1   map[string]string
	// fresh are the SHA-256s whose SHA-1s are not yet in the vault.
	fresh []string
	// batches are the files in the vault, by entry ID.
	batches []string
	timer   *time.Timer
}

// get is a file's SHA-1, or "".
func (b *sumBook) get(sha256 string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sha1[strings.ToLower(sha256)]
}

// lacking reports whether a file's SHA-1 is still to be learned.
func (b *sumBook) lacking(sha256 string) bool {
	return sha256 != "" && b.get(sha256) == ""
}

// reverse is the book read the other way, for the SHA-1s asked about.
func (b *sumBook) reverse(sha1s []string) map[string]string {
	asked := make(map[string]bool, len(sha1s))
	for _, s := range sha1s {
		asked[strings.ToLower(s)] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for sha256, sum := range b.sha1 {
		if asked[sum] {
			out[sha256] = sum
		}
	}
	return out
}

// note records a SHA-1, and arranges for it to be written to the vault
// shortly. write is what does the writing.
func (b *sumBook) note(sha256, sum string, write func()) {
	sha256, sum = strings.ToLower(sha256), strings.ToLower(sum)
	if len(sha256) != 64 || len(sum) != 40 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sha1 == nil {
		b.sha1 = map[string]string{}
	}
	if b.sha1[sha256] == sum {
		return
	}
	b.sha1[sha256] = sum
	b.fresh = append(b.fresh, sha256)
	if b.timer == nil {
		b.timer = time.AfterFunc(sumsDelay, write)
	}
}

// encodeSums writes a batch; decodeSums reads one, skipping any line that is
// not a pair of digests.
func encodeSums(sums map[string]string, keys []string) []byte {
	var out bytes.Buffer
	for _, sha256 := range keys {
		fmt.Fprintf(&out, "%s %s\n", sha256, sums[sha256])
	}
	return out.Bytes()
}

func decodeSums(data []byte, into map[string]string) {
	lines := bufio.NewScanner(bytes.NewReader(data))
	for lines.Scan() {
		sha256, sum, ok := strings.Cut(strings.TrimSpace(lines.Text()), " ")
		if !ok || len(sha256) != 64 || len(sum) != 40 {
			continue
		}
		if _, err := hex.DecodeString(sha256 + sum); err != nil {
			continue
		}
		into[sha256] = sum
	}
}

func sumsFolder(home string) string {
	return vault.JoinPath(vault.JoinPath(home, gallery.MetaDir), sumsDir)
}

// load reads the book from the vault, once for each gallery home.
func (b *sumBook) load(ctx context.Context, v *vault.Vault, home string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded && b.home == home {
		return
	}
	entries, err := v.Descendants(immichScope, sumsFolder(home))
	if err != nil {
		// No folder is no SHA-1s yet.
		entries = nil
	}
	read := map[string]string{}
	var batches []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name, sumsPrefix) || !strings.HasSuffix(e.Name, sumsSuffix) {
			continue
		}
		src, _, err := v.OpenSequential(ctx, e.ID)
		if err != nil {
			log.Printf("immich: reading %s: %v", e.Path(), err)
			return // and try again next time, rather than believe half a book
		}
		data, err := io.ReadAll(src)
		if err != nil {
			log.Printf("immich: reading %s: %v", e.Path(), err)
			return
		}
		decodeSums(data, read)
		batches = append(batches, e.ID)
	}
	// What was learned before the book was read stays learned.
	for sha256, sum := range b.sha1 {
		if _, ok := read[sha256]; !ok {
			read[sha256] = sum
		}
	}
	b.sha1, b.batches, b.home, b.loaded = read, batches, home, true
}

// flush writes the SHA-1s that are not yet in the vault as a new batch, and
// folds the batches into one if there are many.
func (b *sumBook) flush(ctx context.Context, v *vault.Vault) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if !b.loaded || len(b.fresh) == 0 {
		return
	}
	keys, fold := b.fresh, len(b.batches) >= sumsFold
	if fold {
		keys = make([]string, 0, len(b.sha1))
		for sha256 := range b.sha1 {
			keys = append(keys, sha256)
		}
	}
	sort.Strings(keys)
	dir := sumsFolder(b.home)
	name := fmt.Sprintf("%s%d%s", sumsPrefix, time.Now().UnixNano(), sumsSuffix)
	err := v.Mkdirs(immichScope, []string{dir})
	var entry *vault.Entry
	if err == nil {
		entry, _, err = v.Upload(ctx, immichScope, dir, name, encodeSums(b.sha1, keys), vault.UploadOptions{})
	}
	if err != nil {
		// Kept, and tried again with the next one: a locked vault is the
		// usual reason, and it will be unlocked again.
		log.Printf("immich: writing checksums: %v", err)
		return
	}
	b.fresh = nil
	if !fold {
		b.batches = append(b.batches, entry.ID)
		return
	}
	old := b.batches
	b.batches = []string{entry.ID}
	if _, err := v.DeleteMany(ctx, old, nil); err != nil {
		log.Printf("immich: folding checksums: %v", err)
	}
}

// sha1Of reads a file through and answers with its SHA-1 in hex, leaving the
// file at its start.
func sha1Of(src io.ReadSeeker) (string, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	sum := sha1.New()
	if _, err := io.Copy(sum, src); err != nil {
		return "", err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// noteImmichSum writes down a file's SHA-1, to be kept in the vault shortly.
func (s *Server) noteImmichSum(sha256, sum string) {
	s.immichSums.note(sha256, sum, func() {
		v, err := s.Vault()
		if err != nil || !v.Unlocked() {
			return // still in memory; written with the next batch
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		// The book may not have been read yet: a SHA-1 can be learned from
		// an upload before any Immich app has asked for anything.
		s.gallery.mu.Lock()
		lib, home, err := s.loadLibrary(ctx, v, immichScope)
		s.gallery.mu.Unlock()
		if err != nil || lib == nil {
			return
		}
		s.immichSums.load(ctx, v, home)
		s.immichSums.flush(ctx, v)
	})
}

// noteMediaUpload learns the SHA-1 of a picture or a video that has just
// been stored by one of SAND's own doors — SAND Gallery's page or app, or
// SAND Vault's — from the copy of it still in hand. It is what lets an
// Immich app see that a picture SAND Gallery backed up is already stored,
// without sending it to find out. It does nothing unless Immich's API is
// being served, and nothing for a sub vault, which Immich is not shown.
func (s *Server) noteMediaUpload(scope vault.Scope, e *vault.Entry, src io.ReadSeeker) {
	if !s.immichServed.Load() || scope != immichScope || e == nil || e.Hash == "" {
		return
	}
	if gallery.KindOf(e.Name, e.MIME) == gallery.NotMedia || !s.immichSums.lacking(e.Hash) {
		return
	}
	sum, err := sha1Of(src)
	if err != nil {
		return
	}
	s.noteImmichSum(e.Hash, sum)
}

// backfillImmichSums reads, one at a time and in the background, the
// pictures whose SHA-1s are not known, if the server was asked to. One pass
// runs at a time, and a pass ends when the vault locks or nothing is left;
// the next sync starts another.
func (s *Server) backfillImmichSums(l *immichLibrary, v *vault.Vault, items []gallery.Item) {
	if !s.ImmichBackfill || !s.immichBackfilling.CompareAndSwap(false, true) {
		return
	}
	var todo []string
	for _, it := range items {
		if e, err := v.Entry(it.ID); err == nil && s.immichSums.lacking(e.Hash) {
			todo = append(todo, e.ID)
		}
	}
	if len(todo) == 0 {
		s.immichBackfilling.Store(false)
		return
	}
	go func() {
		defer s.immichBackfilling.Store(false)
		log.Printf("immich: learning the checksums of %d files", len(todo))
		done := 0
		for _, id := range todo {
			e, err := v.Entry(id)
			if err != nil || !s.immichSums.lacking(e.Hash) {
				continue
			}
			src, _, err := v.OpenSequential(context.Background(), id)
			if err != nil {
				log.Printf("immich: learning checksums stopped after %d files: %v", done, err)
				return
			}
			sum := sha1.New()
			if _, err := io.Copy(sum, src); err != nil {
				log.Printf("immich: learning checksums stopped after %d files: %v", done, err)
				return
			}
			s.noteImmichSum(e.Hash, hex.EncodeToString(sum.Sum(nil)))
			done++
		}
		log.Printf("immich: learned the checksums of %d files", done)
	}()
}
