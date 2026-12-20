// Package mpegts reads just enough of an MPEG transport stream to answer two
// questions about one: is this a transport stream at all, and how long does
// it run.
//
// A transport stream says neither in a header, because it has no header. It
// is packets of a fixed length, each beginning with the same byte, made to be
// joined in the middle of a broadcast — which is also why a file of one has a
// name that proves nothing (".ts" is a TypeScript source file far more often
// than it is a film) and no running time written anywhere in it.
//
// Sniff answers the first question from a file's first bytes. Meter answers
// the second from the clock the stream carries, as the stream goes past.
// Neither decodes anything: what is inside the packets is ffmpeg's business
// (see internal/remux).
package mpegts

import "time"

// Type is the media type of a transport stream.
const Type = "video/mp2t"

// sync is the byte every packet begins with.
const sync = 0x47

// framing is how a stream's packets are laid out: the distance from one to
// the next, and how far into that distance the packet itself begins.
type framing struct{ size, lead int }

// The three layouts in use. A packet is 188 bytes; a Blu-ray or a camcorder
// puts a four-byte timecode in front of each (M2TS), and some broadcast
// equipment puts sixteen bytes of error correction behind each.
var framings = []framing{{188, 0}, {192, 4}, {204, 0}}

// sniffPackets is how many packets in a row have to look like packets before
// a file is taken for a stream. Three fit in the 512 bytes a file's type is
// usually judged by, in any of the three layouts.
const sniffPackets = 3

// SniffBytes is how much of the start of a file Sniff needs to be sure.
const SniffBytes = 204*(sniffPackets-1) + 4

// Sniff reports whether head is the start of a transport stream: at least
// three packets, from the first byte, each beginning as a packet must.
//
// From the first byte, and not from wherever the first packet might start: a
// stream cut out of the middle of a broadcast can begin partway through a
// packet, and a player copes, but a few bytes that happen to be 0x47 at the
// right distance apart are too easy to find in any file if the search may
// start anywhere. A file with fewer than three packets is not judged to be
// one.
func Sniff(head []byte) bool {
	_, ok := layout(head)
	return ok
}

// layout finds which framing head is in.
func layout(head []byte) (framing, bool) {
	for _, f := range framings {
		if f.fits(head) {
			return f, true
		}
	}
	return framing{}, false
}

// fits reports whether head is packets in this framing: every packet header
// that head holds, up to a handful, and at least sniffPackets of them.
func (f framing) fits(head []byte) bool {
	n := 0
	for at := f.lead; at+4 <= len(head) && n < 8; at += f.size {
		if !packetStart(head[at:]) {
			return false
		}
		n++
	}
	return n >= sniffPackets
}

// packetStart reports whether b begins as a packet does: the sync byte, no
// transport error, and a payload or an adaptation field (to carry neither is
// reserved, and nothing sends it).
func packetStart(b []byte) bool {
	return b[0] == sync && b[1]&0x80 == 0 && b[3]&0x30 != 0
}

// clockHz is the rate of the stream's clock: the program clock reference
// counts 90,000 to the second.
const clockHz = 90000

// clockWrap is where that clock, 33 bits wide, starts again from nought:
// every 26 and a half hours.
const clockWrap = 1 << 33

// maxStep is the longest the clock may jump between two readings and still
// be the same stretch of film. A stream reads its clock out many times a
// second; a jump of ten seconds or more, or any step backwards, is two pieces
// of stream joined, and the time between them is not time the film runs for.
// Ten seconds is also where ffmpeg draws the line when it copies a stream, so
// the two agree about how long a stream with joins in it is.
const maxStep = 10 * clockHz

// giveUpAfter is how far Meter searches for packets, at the start or after
// losing its place, before deciding that what it is reading is not a stream.
const giveUpAfter = 1 << 20

// Meter measures how long a transport stream runs, as the stream is written
// through it.
//
// It adds up the time between one reading of the stream's clock and the next,
// leaving out the jumps where two pieces of stream were joined, so the answer
// is the film's running time whatever the clock happened to start at and
// however many times it starts again. Write never fails and never keeps the
// bytes it is given, so a Meter can sit beside whatever else is reading the
// stream — io.TeeReader is the usual way — at no cost to it.
//
// The zero value is ready to use. A Meter is not safe for concurrent use.
type Meter struct {
	pending []byte // bytes held over: less than one packet, or the head not yet judged
	frame   framing
	framed  bool
	dead    bool  // given up: these are not packets
	seen    int64 // bytes passed over in the search for packets now going on

	pid      int   // the stream whose clock is followed
	readings int   // how many times that clock has been read
	last     int64 // its last reading
	ticks    int64 // the running time so far, in 90 kHz ticks
}

// Write takes the next bytes of the stream. It always accepts all of them.
func (m *Meter) Write(p []byte) (int, error) {
	if m.dead || len(p) == 0 {
		return len(p), nil
	}
	data := p
	if len(m.pending) > 0 {
		m.pending = append(m.pending, p...)
		data = m.pending
	}

	for len(data) > 0 {
		if !m.framed {
			// Find where packets begin: here, or a byte further on.
			if len(data) < SniffBytes {
				break
			}
			if f, ok := layout(data); ok {
				m.frame, m.framed, m.seen = f, true, 0
				continue
			}
			data = data[1:]
			if m.seen++; m.seen > giveUpAfter {
				m.dead, m.pending = true, nil
				return len(p), nil
			}
			continue
		}
		if len(data) < m.frame.size {
			break
		}
		packet := data[m.frame.lead:m.frame.size]
		if packet[0] != sync {
			// The stream slipped: look for packets again from here.
			m.framed = false
			continue
		}
		m.read(packet)
		data = data[m.frame.size:]
	}

	// What is left over is less than was needed to go on; keep it for the
	// next write. Copied, since data may be the caller's own slice.
	m.pending = append(m.pending[:0], data...)
	return len(p), nil
}

// read takes one packet's reading of the clock, if it carries one.
func (m *Meter) read(packet []byte) {
	// An adaptation field, long enough to hold a clock, that says it does.
	if packet[3]&0x20 == 0 || packet[4] < 7 || packet[5]&0x10 == 0 {
		return
	}
	pid := int(packet[1]&0x1f)<<8 | int(packet[2])
	if m.readings > 0 && pid != m.pid {
		// Another programme's clock. One is followed: the first found.
		return
	}
	// The clock's 33 bits at 90 kHz; the 9 bits of finer count after them
	// are less than a tick.
	now := int64(packet[6])<<25 | int64(packet[7])<<17 | int64(packet[8])<<9 |
		int64(packet[9])<<1 | int64(packet[10])>>7

	if m.readings > 0 {
		step := (now - m.last + clockWrap) % clockWrap
		if step < maxStep {
			m.ticks += step
		}
	}
	m.pid, m.last = pid, now
	m.readings++
}

// Duration is how long the stream written so far runs. The second result is
// false when no clock has been found to measure it by: bytes that are not a
// transport stream, or one too short to have read its clock twice.
func (m *Meter) Duration() (time.Duration, bool) {
	if m.readings < 2 {
		return 0, false
	}
	// In two steps: ticks times a second's nanoseconds overflows for a
	// stream a day long.
	whole, part := m.ticks/clockHz, m.ticks%clockHz
	return time.Duration(whole)*time.Second + time.Duration(part)*time.Second/clockHz, true
}
