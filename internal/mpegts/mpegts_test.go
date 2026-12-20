package mpegts

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// packet is one 188-byte packet of the stream pid. With a clock reading (in
// 90 kHz ticks, or -1 for none) it carries an adaptation field holding it.
func packet(pid int, clock int64) []byte {
	p := make([]byte, 188)
	for i := range p {
		p[i] = 0xff
	}
	p[0] = sync
	p[1] = byte(pid >> 8 & 0x1f)
	p[2] = byte(pid)
	p[3] = 0x10 // payload only
	if clock >= 0 {
		p[3] = 0x30 // adaptation field, then payload
		p[4] = 7    // its length: flags and the six bytes of the clock
		p[5] = 0x10 // "a clock reading follows"
		p[6] = byte(clock >> 25)
		p[7] = byte(clock >> 17)
		p[8] = byte(clock >> 9)
		p[9] = byte(clock >> 1)
		p[10] = byte(clock<<7) | 0x7e
		p[11] = 0
	}
	return p
}

// stream is packets end to end, one per clock reading, with two packets
// that carry no clock after each.
func stream(pid int, clocks ...int64) []byte {
	var out []byte
	for _, c := range clocks {
		out = append(out, packet(pid, c)...)
		out = append(out, packet(pid, -1)...)
		out = append(out, packet(0x1fff, -1)...)
	}
	return out
}

// reframe lays 188-byte packets out as another framing does.
func reframe(ts []byte, f framing) []byte {
	var out []byte
	for at := 0; at+188 <= len(ts); at += 188 {
		out = append(out, make([]byte, f.lead)...)
		out = append(out, ts[at:at+188]...)
		out = append(out, make([]byte, f.size-f.lead-188)...)
	}
	return out
}

const second = clockHz

func TestSniffKnowsAStreamFromItsFirstBytes(t *testing.T) {
	ts := stream(0x100, 0, second, 2*second)

	for _, f := range framings {
		framed := reframe(ts, f)
		if !Sniff(framed) {
			t.Errorf("packets %d bytes apart were not taken for a stream", f.size)
		}
		// The 512 bytes a file's type is usually judged by are enough.
		if !Sniff(framed[:512]) {
			t.Errorf("the first 512 bytes of packets %d bytes apart were not enough", f.size)
		}
		// And SniffBytes is what it says: enough, with none to spare.
		if !Sniff(framed[:SniffBytes]) {
			t.Errorf("SniffBytes = %d is not enough for packets %d bytes apart", SniffBytes, f.size)
		}
	}
	if SniffBytes > 512 || Sniff(reframe(ts, framings[2])[:SniffBytes-1]) {
		t.Errorf("SniffBytes = %d: want the least that is enough, and no more than 512", SniffBytes)
	}
}

func TestSniffRefusesWhatIsNotAStream(t *testing.T) {
	ts := stream(0x100, 0, second)

	// A source file that happens to begin with the sync byte, 'G'.
	source := []byte("G" + strings.Repeat("export const answer = 42\n", 40))
	// One with the sync byte in all the right places and nothing else right.
	lookalike := bytes.Repeat([]byte("// a comment line\n"), 60)
	for at := 0; at < len(lookalike); at += 188 {
		lookalike[at] = sync
		lookalike[at+3] = '@' // neither payload nor adaptation field
	}
	broken := append([]byte(nil), ts...)
	broken[188] = 0x48 // the second packet does not begin as one

	for name, head := range map[string][]byte{
		"nothing":                         nil,
		"a TypeScript file":               source,
		"sync bytes and nothing else":     lookalike,
		"two packets":                     ts[:376],
		"a stream that starts mid-packet": ts[7:],
		"a second packet out of place":    broken,
		"a Matroska file":                 append([]byte{0x1a, 0x45, 0xdf, 0xa3}, make([]byte, 600)...),
		"an error marked in a packet":     append(append([]byte{sync, 0x80, 0, 0x10}, make([]byte, 184)...), ts...),
	} {
		if Sniff(head) {
			t.Errorf("%s was taken for a transport stream", name)
		}
	}
}

func measure(data []byte, pieces int) (time.Duration, bool) {
	var m Meter
	for len(data) > 0 {
		n := min(pieces, len(data))
		m.Write(data[:n])
		data = data[n:]
	}
	return m.Duration()
}

func TestMeterAddsUpTheStreamsClock(t *testing.T) {
	cases := []struct {
		name   string
		clocks []int64
		want   time.Duration
	}{
		{"a clock from nought", []int64{0, second, 2 * second, 3 * second}, 3 * time.Second},
		{"a clock that starts anywhere", []int64{600 * second, 601 * second, 602*second + second/2}, 2500 * time.Millisecond},
		{"a clock that wraps", []int64{clockWrap - second, 0, second}, 2 * time.Second},
		// Two pieces joined: the second starts its clock again. Three
		// seconds of the first, two of the second, and nothing for the join.
		{"a clock that starts again", []int64{50 * second, 51 * second, 52 * second, 53 * second, 0, second, 2 * second}, 5 * time.Second},
		{"a clock that leaps ahead", []int64{0, second, 3600 * second, 3601 * second}, 2 * time.Second},
		// A gap shorter than the limit is the film standing still, and counts.
		{"a short gap", []int64{0, second, 6 * second, 7 * second}, 7 * time.Second},
	}
	for _, c := range cases {
		ts := stream(0x100, c.clocks...)
		// Whole, and in pieces that never line up with a packet.
		for _, pieces := range []int{len(ts), 1, 187, 189, 1000} {
			got, ok := measure(ts, pieces)
			if !ok || got != c.want {
				t.Errorf("%s, %d bytes at a time: %v (%v), want %v", c.name, pieces, got, ok, c.want)
			}
		}
		for _, f := range framings[1:] {
			if got, ok := measure(reframe(ts, f), 4096); !ok || got != c.want {
				t.Errorf("%s, packets %d bytes apart: %v (%v), want %v", c.name, f.size, got, ok, c.want)
			}
		}
	}
}

func TestMeterFollowsOneClock(t *testing.T) {
	// Two programmes in one stream, each with a clock of its own.
	var ts []byte
	for i := int64(0); i < 5; i++ {
		ts = append(ts, packet(0x100, i*second)...)
		ts = append(ts, packet(0x200, 9000*second+i*3*second)...)
		ts = append(ts, packet(0x1fff, -1)...)
	}
	if got, ok := measure(ts, 4096); !ok || got != 4*time.Second {
		t.Errorf("two clocks measured as %v (%v), want the first's 4s", got, ok)
	}
}

func TestMeterFindsItsPlaceAgain(t *testing.T) {
	a := stream(0x100, 0, second, 2*second)
	b := stream(0x100, 3*second, 4*second, 5*second)

	// A stream that starts partway through a packet, and one with a
	// stretch of something else in the middle of it.
	if got, ok := measure(a[40:], 500); !ok || got != time.Second {
		t.Errorf("a stream starting mid-packet measured as %v (%v), want 1s", got, ok)
	}
	torn := append(append(append([]byte(nil), a...), bytes.Repeat([]byte{0xaa}, 1000)...), b...)
	if got, ok := measure(torn, 333); !ok || got != 5*time.Second {
		t.Errorf("a stream with a tear in it measured as %v (%v), want 5s", got, ok)
	}
}

func TestMeterSaysWhenThereIsNothingToMeasureBy(t *testing.T) {
	var none Meter
	if _, ok := none.Duration(); ok {
		t.Error("a meter given nothing has a duration")
	}
	if _, ok := measure(stream(0x100, 7*second), 4096); ok {
		t.Error("one reading of a clock was measured")
	}
	if _, ok := measure(stream(0x100, -1, -1, -1, -1), 4096); ok {
		t.Error("a stream with no clock was measured")
	}

	// Megabytes of something else: it gives up, takes what it is given
	// and holds on to none of it.
	var m Meter
	junk := bytes.Repeat([]byte("not a stream at all. "), 100000)
	if n, err := m.Write(junk); n != len(junk) || err != nil {
		t.Errorf("Write = %d, %v; want all %d bytes and no error", n, err, len(junk))
	}
	if _, ok := m.Duration(); ok || !m.dead || len(m.pending) != 0 {
		t.Errorf("after %d bytes of text: dead=%v, holding %d bytes", len(junk), m.dead, len(m.pending))
	}
}

// Against the real thing, where there is an ffmpeg to make one: a stream
// ffmpeg wrote, and the same stream twice over, which is what a recording
// joined from two pieces looks like.
func TestMeterAgreesWithFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg on this machine")
	}
	file := filepath.Join(t.TempDir(), "film.ts")
	out, err := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=d=6:s=160x90:r=25",
		"-f", "lavfi", "-i", "sine=d=6",
		"-c:v", "mpeg2video", "-c:a", "mp2", "-f", "mpegts", file).CombinedOutput()
	if err != nil {
		t.Skipf("this ffmpeg cannot make the fixture: %v: %s", err, out)
	}
	ts, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !Sniff(ts[:512]) {
		t.Error("a stream ffmpeg wrote was not taken for one")
	}

	near := func(got, want time.Duration) bool { return (got - want).Abs() < 500*time.Millisecond }
	var m Meter
	io.Copy(&m, bytes.NewReader(ts))
	if got, ok := m.Duration(); !ok || !near(got, 6*time.Second) {
		t.Errorf("six seconds of film measured as %v (%v)", got, ok)
	}
	io.Copy(&m, bytes.NewReader(ts))
	if got, ok := m.Duration(); !ok || !near(got, 12*time.Second) {
		t.Errorf("the same six seconds twice measured as %v (%v)", got, ok)
	}
}
