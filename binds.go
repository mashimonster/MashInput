package main

import (
	"math"
	"strings"
	"time"
)

// Bind says what a physical button does. To holds up to 3 targets, "none"
// alone disables the button. Turbo pulses the targets while held (0 = off,
// up to 30 Hz). Cont makes one press switch the targets on and the next off.
type Bind struct {
	To    []string `json:"to"`
	Turbo int      `json:"turbo"`
	Cont  bool     `json:"cont"`
}

const trigPress = 0.5 // a trigger counts as pressed past this

// Sources and targets share one set of names.
var targetNames = []string{"a", "b", "x", "y", "lb", "rb", "lt", "rt", "ls", "rs", "up", "down", "left", "right", "start", "back"}
var bindNames = append(append([]string{}, targetNames...), extraNames...) // extras can be pressed but not pressed for

func inList(l []string, n string) bool {
	for _, b := range l {
		if b == n {
			return true
		}
	}
	return false
}

func validBind(n string) bool { return inList(bindNames, n) }

func (b *Bind) fix(self string) {
	var to []string
	seen := map[string]bool{}
	for _, t := range b.To {
		t = strings.ToLower(t)
		if (t == "none" || inList(targetNames, t)) && !seen[t] && len(to) < 3 {
			seen[t] = true
			to = append(to, t)
		}
	}
	if seen["none"] {
		to = []string{"none"}
	}
	if len(to) == 0 {
		to = []string{defaultTarget(self)}
	}
	b.To = to
	b.Turbo = clampI(b.Turbo, 0, 30)
}

func clampI(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// defaultTarget is what an unset button does: itself, or nothing for extra buttons.
func defaultTarget(self string) string {
	if inList(extraNames, self) {
		return "none"
	}
	return self
}

func (b Bind) isDefault(self string) bool {
	return len(b.To) == 1 && b.To[0] == defaultTarget(self) && b.Turbo == 0 && !b.Cont
}

// fixBinds cleans the map and turns old one-to-one remaps into binds.
func (s *Settings) fixBinds() {
	if s.Binds == nil {
		s.Binds = map[string]Bind{}
	}
	for from, to := range s.Remap {
		if _, ok := s.Binds[from]; !ok && validBind(from) {
			s.Binds[from] = Bind{To: []string{to}}
		}
	}
	s.Remap = nil
	for k, b := range s.Binds {
		if !validBind(k) {
			delete(s.Binds, k)
			continue
		}
		b.fix(k)
		if b.isDefault(k) {
			delete(s.Binds, k)
		} else {
			s.Binds[k] = b
		}
	}
}

var buttonBits = map[string]uint16{
	"up": 0x0001, "down": 0x0002, "left": 0x0004, "right": 0x0008,
	"start": 0x0010, "back": 0x0020, "ls": 0x0040, "rs": 0x0080,
	"lb": 0x0100, "rb": 0x0200, "a": 0x1000, "b": 0x2000, "x": 0x4000, "y": 0x8000,
}

const (
	btnUp   = 0x0001
	btnDown = 0x0002
	btnLeft = 0x0004
	btnRght = 0x0008
	btnBack = 0x0020
	btnRS   = 0x0080
	dpadAll = btnUp | btnDown | btnLeft | btnRght
)

// fxState keeps what the button features remember between reports.
type fxState struct {
	on    map[string]bool      // Cont toggles
	prev  map[string]bool      // last pressed state per source
	since map[string]time.Time // when a source (or toggle) started, for turbo
	keep  byte                 // diagonal lock: 'v' or 'h' wins while both are held
}

func (f *fxState) reset() { *f = fxState{} }

func pressedSource(raw State, n string) bool {
	switch n {
	case "lt":
		return raw.LT > trigPress
	case "rt":
		return raw.RT > trigPress
	}
	for i, e := range extraNames {
		if e == n {
			return raw.Extra&(1<<uint(i)) != 0
		}
	}
	return raw.Buttons&buttonBits[n] != 0
}

// apply runs the button features on a report whose sticks and triggers are already processed.
func (f *fxState) apply(c *Config, now time.Time, raw, out State) State {
	if f.on == nil {
		f.on, f.prev, f.since = map[string]bool{}, map[string]bool{}, map[string]time.Time{}
	}
	var bits uint16
	var lt, rt = out.LT, out.RT
	var addLT, addRT bool
	for _, n := range bindNames {
		p := pressedSource(raw, n)
		b, custom := c.Binds[n]
		if !custom {
			if p && n != "lt" && n != "rt" {
				bits |= buttonBits[n]
			}
			f.prev[n] = p
			continue
		}
		if n == "lt" {
			lt = 0
		} else if n == "rt" {
			rt = 0
		}
		active := p
		if b.Cont {
			if p && !f.prev[n] {
				f.on[n] = !f.on[n]
				f.since[n] = now
			}
			active = f.on[n]
		} else if p && !f.prev[n] {
			f.since[n] = now
		}
		f.prev[n] = p
		if active && b.Turbo > 0 {
			ph := int(now.Sub(f.since[n]).Seconds() * float64(b.Turbo) * 2)
			active = ph%2 == 0
		}
		if !active {
			continue
		}
		for _, t := range b.To {
			switch t {
			case "none":
			case "lt":
				addLT = true
			case "rt":
				addRT = true
			default:
				bits |= buttonBits[t]
			}
		}
	}
	if addLT {
		lt = 1
	}
	if addRT {
		rt = 1
	}
	bits |= raw.Buttons & 0x0400 // guide passes through
	o := out
	o.LT, o.RT = lt, rt

	if c.SwapDpad { // the left stick becomes the D-pad and the D-pad becomes the left stick
		var dp uint16
		if out.LX < -0.5 {
			dp |= btnLeft
		}
		if out.LX > 0.5 {
			dp |= btnRght
		}
		if out.LY > 0.5 {
			dp |= btnUp
		}
		if out.LY < -0.5 {
			dp |= btnDown
		}
		var x, y float64
		if bits&btnLeft != 0 {
			x--
		}
		if bits&btnRght != 0 {
			x++
		}
		if bits&btnUp != 0 {
			y++
		}
		if bits&btnDown != 0 {
			y--
		}
		if x != 0 && y != 0 {
			x, y = x*math.Sqrt2/2, y*math.Sqrt2/2
		}
		o.LX, o.LY = x, y
		bits = bits&^dpadAll | dp
	}
	if c.DpadLock {
		v, h := bits&(btnUp|btnDown) != 0, bits&(btnLeft|btnRght) != 0
		if v && h {
			if f.keep == 0 {
				f.keep = 'v'
				if f.prev["_h"] && !f.prev["_v"] {
					f.keep = 'h'
				}
			}
			if f.keep == 'v' {
				bits &^= btnLeft | btnRght
			} else {
				bits &^= btnUp | btnDown
			}
		} else {
			f.keep = 0
		}
		f.prev["_v"], f.prev["_h"] = v, h
	}
	o.Buttons = bits
	return o
}
