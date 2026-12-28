package main

import (
	"encoding/binary"
	"math"
)

// ds4Report turns an Xbox-style state into a DualShock 4 input report (the 10 bytes after
// the two header words). Xbox A/B/X/Y become Cross/Circle/Square/Triangle, LB/RB become L1/R1,
// Back/Start become Share/Options.
func ds4Report(s State) [10]byte {
	var r [10]byte
	b := func(v float64) byte { return byte(clampF(math.Round(127.5+v*127.5), 0, 255)) }
	r[0], r[1], r[2], r[3] = b(s.LX), b(-s.LY), b(s.RX), b(-s.RY)
	hat := uint16(8)
	u, d, l, rt := s.Buttons&btnUp != 0, s.Buttons&btnDown != 0, s.Buttons&btnLeft != 0, s.Buttons&btnRght != 0
	switch {
	case u && rt:
		hat = 1
	case rt && d:
		hat = 3
	case d && l:
		hat = 5
	case l && u:
		hat = 7
	case u:
		hat = 0
	case rt:
		hat = 2
	case d:
		hat = 4
	case l:
		hat = 6
	}
	btn := hat
	for _, m := range [][2]uint16{{0x4000, 0x10}, {0x1000, 0x20}, {0x2000, 0x40}, {0x8000, 0x80}, {0x0100, 0x100}, {0x0200, 0x200},
		{0x0020, 0x1000}, {0x0010, 0x2000}, {0x0040, 0x4000}, {0x0080, 0x8000}} {
		if s.Buttons&m[0] != 0 {
			btn |= m[1]
		}
	}
	if s.LT > 0.1 {
		btn |= 0x400
	}
	if s.RT > 0.1 {
		btn |= 0x800
	}
	binary.LittleEndian.PutUint16(r[4:], btn)
	r[7] = byte(clampF(s.LT, 0, 1)*255 + 0.5)
	r[8] = byte(clampF(s.RT, 0, 1)*255 + 0.5)
	return r
}
