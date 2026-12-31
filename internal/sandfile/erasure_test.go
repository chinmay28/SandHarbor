package sandfile

import (
	"bytes"
	"strings"
	"testing"
)

// The erasure layout (version 4) is what a file written under a k-of-n scheme
// is stored as: version 3's header with the code's shape spliced in. These are
// its own tests; the chunked and whole-file layouts have theirs beside them.

func makeErasureHeader(shard, data, total uint8, chunkIndex uint32) *Header {
	h := makeChunkHeader(1, chunkIndex)
	h.Version = ErasureFormatVersion
	h.PartNumber = shard
	h.DataShards = data
	h.TotalShards = total
	return h
}

func TestErasureRoundTrip(t *testing.T) {
	meta := makeChunkMetadata()
	partData := []byte("one shard of a chunk under a three-of-five code")

	// Every shard of the code, including the ones past three that the older
	// layouts could not number.
	for shard := uint8(1); shard <= 5; shard++ {
		blob, err := Seal(makeErasureHeader(shard, 3, 5, 7), meta, partData, testKey())
		if err != nil {
			t.Fatalf("Seal shard %d: %v", shard, err)
		}
		part, err := ReadPart(blob)
		if err != nil {
			t.Fatalf("ReadPart shard %d: %v", shard, err)
		}
		h := part.Header
		if h.Version != ErasureFormatVersion || h.PartNumber != shard || h.ChunkIndex != 7 {
			t.Errorf("shard %d read back as version %d, shard %d, chunk %d", shard, h.Version, h.PartNumber, h.ChunkIndex)
		}
		if h.DataShards != 3 || h.TotalShards != 5 {
			t.Errorf("shard %d read back as a %d-of-%d code, want 3-of-5", shard, h.DataShards, h.TotalShards)
		}

		gotMeta, gotData, err := part.Open(testKey())
		if err != nil {
			t.Fatalf("Open shard %d: %v", shard, err)
		}
		if *gotMeta != *meta {
			t.Errorf("shard %d metadata = %+v, want %+v", shard, gotMeta, meta)
		}
		if !bytes.Equal(gotData, partData) {
			t.Errorf("shard %d data did not survive the round trip", shard)
		}
	}
}

// The code's shape is in the clear, so it has to be authenticated: a shard
// re-labelled as belonging to a different code must not open.
func TestErasureShapeIsAuthenticated(t *testing.T) {
	blob, err := Seal(makeErasureHeader(2, 3, 5, 0), makeChunkMetadata(), []byte("shard"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	// magic(4) version(1) shard(1) archive(16) chunk(4) k(1) n(1)
	const dataShardsAt, totalShardsAt, shardAt = 26, 27, 5

	for name, change := range map[string]func([]byte){
		"data shards":  func(b []byte) { b[dataShardsAt] = 2 },
		"total shards": func(b []byte) { b[totalShardsAt] = 6 },
		"shard number": func(b []byte) { b[shardAt] = 3 },
	} {
		forged := bytes.Clone(blob)
		change(forged)
		part, err := ReadPart(forged)
		if err != nil {
			t.Fatalf("%s: ReadPart refused a well-formed header: %v", name, err)
		}
		if _, _, err := part.Open(testKey()); err == nil {
			t.Errorf("a shard with its %s changed still opened", name)
		}
	}
}

func TestErasureRefusesAShardOutsideItsCode(t *testing.T) {
	for name, h := range map[string]*Header{
		"shard zero":               makeErasureHeader(0, 3, 5, 0),
		"shard past the last":      makeErasureHeader(6, 3, 5, 0),
		"no data shards":           makeErasureHeader(1, 0, 5, 0),
		"fewer shards than needed": makeErasureHeader(1, 4, 3, 0),
	} {
		if _, err := MarshalHeader(h); err == nil {
			t.Errorf("%s: MarshalHeader wrote it", name)
		}
	}

	// And the same on the way in: a header that was never ours to write.
	blob, err := Seal(makeErasureHeader(5, 3, 5, 0), makeChunkMetadata(), []byte("shard"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	forged := bytes.Clone(blob)
	forged[27] = 4 // a code of four shards cannot have a fifth
	if _, err := ReadPart(forged); err == nil || !strings.Contains(err.Error(), "shard number") {
		t.Errorf("ReadPart of shard 5 of 4: %v, want it refused by its number", err)
	}
}

func TestErasureReadRefusesATruncatedPart(t *testing.T) {
	blob, err := Seal(makeErasureHeader(1, 3, 5, 0), makeChunkMetadata(), []byte("shard data"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	// Cut at every length short of the whole: inside the header, inside the
	// payload's length, inside the payload. None may parse, none may panic.
	for n := 5; n < len(blob); n++ {
		if _, err := ReadPart(blob[:n]); err == nil {
			t.Fatalf("a part cut to %d of %d bytes parsed", n, len(blob))
		}
	}
}

// OpenInPlace is Open without the second buffer. It has to give the same
// answer for every layout, and refuse what Open refuses.
func TestOpenInPlaceMatchesOpen(t *testing.T) {
	partData := bytes.Repeat([]byte("in place "), 500)
	cases := map[string]struct {
		h *Header
		m *Metadata
	}{
		"whole file": {makeTestHeader(2), makeTestMetadata("letter.txt")},
		"chunked":    {makeChunkHeader(3, 1), makeChunkMetadata()},
		"erasure":    {makeErasureHeader(4, 3, 5, 2), makeChunkMetadata()},
	}
	for name, c := range cases {
		blob, err := Seal(c.h, c.m, partData, testKey())
		if err != nil {
			t.Fatalf("%s: Seal: %v", name, err)
		}

		part, err := ReadPart(bytes.Clone(blob))
		if err != nil {
			t.Fatalf("%s: ReadPart: %v", name, err)
		}
		wantMeta, wantData, err := part.Open(testKey())
		if err != nil {
			t.Fatalf("%s: Open: %v", name, err)
		}

		part, err = ReadPart(bytes.Clone(blob))
		if err != nil {
			t.Fatalf("%s: ReadPart: %v", name, err)
		}
		gotMeta, gotData, err := part.OpenInPlace(testKey())
		if err != nil {
			t.Fatalf("%s: OpenInPlace: %v", name, err)
		}
		if *gotMeta != *wantMeta {
			t.Errorf("%s: OpenInPlace metadata = %+v, Open's = %+v", name, gotMeta, wantMeta)
		}
		if !bytes.Equal(gotData, wantData) || !bytes.Equal(gotData, partData) {
			t.Errorf("%s: OpenInPlace returned different data from Open", name)
		}

		// The wrong key, and a flipped byte, are refused as Open refuses them.
		part, _ = ReadPart(bytes.Clone(blob))
		if _, _, err := part.OpenInPlace(bytes.Repeat([]byte{0x11}, 32)); err == nil {
			t.Errorf("%s: OpenInPlace opened under the wrong key", name)
		}
		tampered := bytes.Clone(blob)
		tampered[len(tampered)-1] ^= 1
		part, _ = ReadPart(tampered)
		if _, _, err := part.OpenInPlace(testKey()); err == nil {
			t.Errorf("%s: OpenInPlace opened a tampered part", name)
		}
	}
}

func TestOpenInPlaceOfAnEmptyPartIsPresentButEmpty(t *testing.T) {
	blob, err := sealV1(makeTestHeader(1), makeTestMetadata("empty"), nil, testKey())
	if err != nil {
		t.Fatal(err)
	}
	part, err := ReadPart(blob)
	if err != nil {
		t.Fatal(err)
	}
	_, data, err := part.OpenInPlace(testKey())
	if err != nil {
		t.Fatalf("OpenInPlace: %v", err)
	}
	if data == nil || len(data) != 0 {
		t.Errorf("an empty part came back as %v, want an empty slice that is not nil", data)
	}
}
