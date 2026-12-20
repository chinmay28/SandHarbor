// Package mpegtstest builds small MPEG transport streams in memory, for tests
// of anything that is handed one. They are packets and a clock, and nothing a
// player could show.
package mpegtstest

import "time"

// Hz is how many ticks of a stream's clock make a second.
const Hz = 90000

// Packet is one 188-byte packet of the stream pid. With a clock reading —
// in ticks, or -1 for none — it carries an adaptation field holding it.
func Packet(pid int, clock int64) []byte {
	p := make([]byte, 188)
	for i := range p {
		p[i] = 0xff
	}
	p[0] = 0x47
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

// Stream is packets end to end: one of the stream pid for each clock
// reading given, in ticks, each followed by a packet of the same stream that
// carries no clock and one of padding.
func Stream(pid int, clocks ...int64) []byte {
	out := make([]byte, 0, len(clocks)*3*188)
	for _, c := range clocks {
		out = append(out, Packet(pid, c)...)
		out = append(out, Packet(pid, -1)...)
		out = append(out, Packet(0x1fff, -1)...)
	}
	return out
}

// Running is a stream whose clock runs for d, read out once a second, from
// the ten minutes past nought that streams tend to start at.
func Running(d time.Duration) []byte {
	var clocks []int64
	for at := time.Duration(0); at <= d; at += time.Second {
		clocks = append(clocks, 600*Hz+int64(at/time.Second)*Hz)
	}
	return Stream(0x100, clocks...)
}
