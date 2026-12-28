package main

import (
	"math"
	"sort"
	"strings"
)

// State is one controller sample. Sticks are -1..1 with up positive.
type State struct {
	LX, LY, RX, RY float64
	LT, RT         float64
	Buttons        uint16
	Extra          uint16 // extra buttons from a raw HID pad (not used yet)
}

// CPoint is one point of a custom response curve, both values in percent.
type CPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Stick struct {
	Shape    string     `json:"shape"`    // circle, cross, square
	Source   string     `json:"source"`   // off, standard, custom
	Inner    float64    `json:"inner"`    // deadzone size, 0..100
	Outer    float64    `json:"outer"`    // max output reached, 0..100
	Adv      bool       `json:"adv"`      // use the separate yaw and pitch deadzones below
	DzX      float64    `json:"dzx"`      // left and right (yaw) deadzone, cross and square
	DzY      float64    `json:"dzy"`      // up and down (pitch) deadzone, cross and square
	Mode     string     `json:"mode"`     // smooth: start from zero after the deadzone, jump: true position
	Anti     float64    `json:"anti"`     // 0..100
	Corners  float64    `json:"corners"`  // square only: 0..100, extra stretch beyond the Steam-matching square (0 = Steam)
	Curve    string     `json:"curve"`    // linear, relaxed, extraRelaxed, aggressive, extraAggressive, wide, custom
	Pts      [3]float64 `json:"pts"`      // old custom curve at 25/50/75 percent (kept to upgrade old settings)
	CPts     []CPoint   `json:"cpts"`     // custom curve: any number of points, in percent
	Snap     float64    `json:"snap"`     // straight-line snap in degrees, 0 = off
	SensX    float64    `json:"sx"`       // yaw sensitivity percent
	SensY    float64    `json:"sy"`       // pitch sensitivity percent
	Snapback bool       `json:"snapback"` // hide the bounce when the stick is released
	InvX     bool       `json:"invx"`
	InvY     bool       `json:"invy"`
	CenterX  float64    `json:"cx"` // -0.3..0.3
	CenterY  float64    `json:"cy"`
}

type Trig struct {
	Inner float64 `json:"inner"`
	Outer float64 `json:"outer"`
}

// Settings is everything a profile remembers.
type Settings struct {
	Left   Stick             `json:"left"`
	Right  Stick             `json:"right"`
	LT     Trig              `json:"lt"`
	RT     Trig              `json:"rt"`
	PollHz int               `json:"pollHz"`
	Stall  Stall             `json:"stall"`
	Remap  map[string]string `json:"remap"`
}

// Stall raises the stick deadzones for a split second after the jump button is
// pressed, so small stick wobble cannot spoil a stall while the normal deadzone stays low.
type Stall struct {
	Enabled bool    `json:"enabled"`
	Btn     string  `json:"btn"`   // the jump button: a, b, x, y, lb or rb
	Extra   float64 `json:"extra"` // percentage points added to the deadzone
	Ms      int     `json:"ms"`    // how long the raised deadzone lasts
	Left    bool    `json:"left"`
	Right   bool    `json:"right"`
}

func (s *Stall) button() string {
	switch s.Btn {
	case "b", "x", "y", "lb", "rb":
		return s.Btn
	}
	return "a"
}

func (s *Stall) extra() float64 {
	if s.Extra < 1 {
		return 15
	}
	return math.Min(s.Extra, 40)
}

func (s *Stall) ms() int {
	if s.Ms < 20 {
		return 150
	}
	return min(s.Ms, 1000)
}

// stallStick raises the deadzone of a copy of the stick settings.
func stallStick(s *Stick, extra float64) {
	dz := s.Inner
	switch s.Source {
	case "off":
		dz = 0
		s.Adv = false
	case "standard":
		dz = 8
		s.Adv = false
	}
	s.Source = "custom"
	top := math.Max(s.Outer-1, 0)
	s.Inner = math.Min(dz+extra, math.Min(top, 90))
	if s.Adv {
		s.DzX = math.Min(s.DzX+extra, math.Min(top, 90))
		s.DzY = math.Min(s.DzY+extra, math.Min(top, 90))
	}
}

type Profile struct {
	Name     string   `json:"name"`
	Settings Settings `json:"settings"`
}

// Shortcuts load a profile by holding Back and pressing a direction.
type Shortcuts struct {
	Enabled bool   `json:"enabled"`
	Up      string `json:"up"`
	Right   string `json:"right"`
	Down    string `json:"down"`
	Left    string `json:"left"`
}

type Config struct {
	Settings
	Bypass    bool      `json:"bypass"`
	Input     InputCfg  `json:"input"`
	Source    int       `json:"source"` // -1 auto, else XInput slot 0..3
	Output    string    `json:"output"` // what games see: "xbox" (default) or "ps"
	Shortcuts Shortcuts `json:"shortcuts"`
	Profiles  []Profile `json:"profiles"`
	Welcomed  bool      `json:"welcomed"` // false until the first-start question has been answered
}

func defaultStick() Stick {
	return Stick{Shape: "circle", Source: "custom", Inner: 10, Outer: 100, DzX: 10, DzY: 10, Mode: "smooth",
		Corners: 0, Curve: "linear", Pts: [3]float64{25, 50, 75}, SensX: 100, SensY: 100}
}

func defaultSettings() Settings {
	return Settings{Left: defaultStick(), Right: defaultStick(),
		LT: Trig{0, 100}, RT: Trig{0, 100}, PollHz: 1000, Remap: map[string]string{},
		Stall: Stall{Btn: "a", Extra: 15, Ms: 150, Left: true, Right: true}}
}

func defaultConfig() Config {
	return Config{Settings: defaultSettings(), Source: -1, Input: InputCfg{Mode: "xinput", Map: map[string]HidSrc{}}, Profiles: []Profile{}}
}

func clampF(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func (s *Stick) fix() {
	if s.Shape != "cross" && s.Shape != "square" {
		s.Shape = "circle"
	}
	if s.Source != "off" && s.Source != "standard" {
		s.Source = "custom"
	}
	if s.Mode != "jump" {
		s.Mode = "smooth"
	}
	switch s.Curve {
	case "linear", "relaxed", "extraRelaxed", "aggressive", "extraAggressive", "wide", "custom":
	default:
		s.Curve = "linear"
	}
	s.Inner = clampF(s.Inner, 0, 99)
	s.Outer = clampF(s.Outer, s.Inner+1, 100)
	s.DzX = clampF(s.DzX, 0, 99)
	s.DzY = clampF(s.DzY, 0, 99)
	s.Anti = clampF(s.Anti, 0, 100)
	s.Corners = clampF(s.Corners, 0, 100)
	s.Snap = clampF(s.Snap, 0, 20)
	s.SensX = clampF(s.SensX, 0, 200)
	s.SensY = clampF(s.SensY, 0, 200)
	s.CenterX = clampF(s.CenterX, -0.3, 0.3)
	s.CenterY = clampF(s.CenterY, -0.3, 0.3)
	for i := range s.Pts {
		s.Pts[i] = clampF(s.Pts[i], 0, 100)
	}
	s.fixCurve()
}

// fixCurve cleans the custom curve points: inside the graph, in order, not stacked on top of
// each other. An old three-point curve becomes three points.
func (s *Stick) fixCurve() {
	if len(s.CPts) == 0 && s.Curve == "custom" {
		s.CPts = []CPoint{{25, s.Pts[0]}, {50, s.Pts[1]}, {75, s.Pts[2]}}
	}
	var pts []CPoint
	for _, p := range s.CPts {
		if math.IsNaN(p.X) || math.IsNaN(p.Y) || p.X <= 0 || p.X >= 100 {
			continue
		}
		pts = append(pts, CPoint{p.X, clampF(p.Y, 0, 100)})
	}
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].X < pts[j].X })
	out := []CPoint{}
	for _, p := range pts {
		if n := len(out); n > 0 && p.X-out[n-1].X < 0.2 {
			continue
		}
		if len(out) < 40 {
			out = append(out, p)
		}
	}
	s.CPts = out
}

func (t *Trig) fix() {
	t.Inner = clampF(t.Inner, 0, 99)
	t.Outer = clampF(t.Outer, t.Inner+1, 100)
}

func (s *Settings) fix() {
	s.Left.fix()
	s.Right.fix()
	s.LT.fix()
	s.RT.fix()
	switch s.PollHz {
	case 125, 250, 500, 1000, 2000, 4000, 8000:
	default:
		s.PollHz = 1000
	}
	if s.Remap == nil {
		s.Remap = map[string]string{}
	}
}

func cleanName(n string) string {
	n = strings.TrimSpace(n)
	if r := []rune(n); len(r) > 40 {
		n = string(r[:40])
	}
	return n
}

// dropTweaks resets the old "stick tweaks" (removed from the menu) so a saved
// value can no longer act without being visible anywhere.
func (s *Settings) dropTweaks() {
	for _, k := range []*Stick{&s.Left, &s.Right} {
		k.Snap, k.SensX, k.SensY, k.Snapback = 0, 100, 100, false
		k.InvX, k.InvY, k.CenterX, k.CenterY = false, false, 0, 0
	}
}

func (c *Config) fix() {
	c.Settings.dropTweaks()
	c.Settings.fix()
	c.Input.fix()
	if c.Output != "ps" {
		c.Output = "xbox"
	}
	if c.Source < -1 || c.Source > 3 {
		c.Source = -1
	}
	if len(c.Profiles) > 40 {
		c.Profiles = c.Profiles[:40]
	}
	if c.Profiles == nil {
		c.Profiles = []Profile{}
	}
	for i := range c.Profiles {
		c.Profiles[i].Name = cleanName(c.Profiles[i].Name)
		c.Profiles[i].Settings.dropTweaks()
		c.Profiles[i].Settings.fix()
	}
	sc := &c.Shortcuts
	sc.Up, sc.Right, sc.Down, sc.Left = cleanName(sc.Up), cleanName(sc.Right), cleanName(sc.Down), cleanName(sc.Left)
}

func curveFn(s *Stick, t float64) float64 {
	switch s.Curve {
	case "relaxed":
		return math.Pow(t, 1.6)
	case "extraRelaxed":
		return math.Pow(t, 2.3)
	case "aggressive":
		return math.Pow(t, 0.6)
	case "extraAggressive":
		return math.Pow(t, 0.4)
	case "wide":
		return t * t * (3 - 2*t)
	case "custom":
		px, py := 0.0, 0.0
		for _, p := range s.CPts {
			if t <= p.X/100 {
				return py + (p.Y/100-py)*(t-px)/math.Max(p.X/100-px, 1e-9)
			}
			px, py = p.X/100, p.Y/100
		}
		return py + (1-py)*(t-px)/math.Max(1-px, 1e-9)
	}
	return t
}

// zones returns the deadzone for a circle, for the left-right axis and for the
// up-down axis, plus the max-output point, all as 0..1 fractions.
func (s *Stick) zones() (dc, dx, dy, ou float64) {
	switch s.Source {
	case "off":
		return 0, 0, 0, 1
	case "standard":
		return .08, .08, .08, 1
	}
	dc = s.Inner / 100
	dx, dy = dc, dc
	if s.Adv {
		dx, dy = s.DzX/100, s.DzY/100
	}
	return dc, dx, dy, s.Outer / 100
}

// ramp maps a deflection 0..1 to an output 0..1 through the deadzone dz, the
// max-output point ou, the curve and the anti-deadzone.
func ramp(s *Stick, m, dz, ou float64) float64 {
	if m <= dz {
		return 0
	}
	ou = math.Max(ou, dz+0.01)
	var t float64
	if s.Mode == "jump" {
		t = clampF(m/ou, 0, 1)
	} else {
		t = clampF((m-dz)/(ou-dz), 0, 1)
	}
	a := s.Anti / 100
	return a + (1-a)*curveFn(s, t)
}

// Circle: one radial deadzone. Square and Cross: each axis has its own
// deadzone, so the dead area is a cross. Cross also keeps the result inside
// the round gate; Square stretches the round stick out to the square corners
// first so both axes can reach full on a diagonal.
// Square shape constants, fitted to Steam Input from screen recordings at
// deadzone 0 / max 80 and deadzone 15 / max 80, plus screenshots at 10 / 88.
const (
	sqDz  = 1.135  // Steam's ramp starts at this multiple of the deadzone you set
	sqOu  = 0.9725 // and ends at this share of the max output you set
	sqTau = 0.4612 // how quickly the smaller axis is lifted as you move off straight
	sqSm  = 0.4989 // how much the smaller axis is lifted at most
	sqC   = 1.1646 // the lifting fades as the deadzone grows (see sqWeight)
	sqPow = 2.6876 // and the bigger axis' stretch fades faster than the smaller axis' lift
	sqSw  = 0.9025
)

// Cross constants, fitted to a Steam Input recording at deadzone 0 / max 88.
const (
	crOu = 0.9825 // the ramp ends at this share of the max output you set
	crC  = 0.3234 // the smaller axis is lifted by up to this much once the bigger one is at the edge
	crB0 = 1.0147 // the lift starts when the bigger axis reaches this multiple of the max output
	crB1 = 1.2432 // and is complete at this multiple
)

// sqWeight is 1 at deadzone 0 and drops slowly as the deadzone grows.
func sqWeight(dz float64) float64 { return 1 / (1 + math.Sqrt(sqSw*dz/sqC)) }

func stickOut(s *Stick, x, y float64) (float64, float64) {
	dc, dx, dy, ou := s.zones()
	var ox, oy float64
	if s.Shape == "circle" {
		if m := math.Hypot(x, y); m >= 1e-6 {
			k := ramp(s, m, dc, ou) / m
			ox, oy = x*k, y*k
		}
	} else {
		if s.Shape == "square" {
			// Steam's Square turns the circular gate into a square one: the bigger axis is
			// stretched by about 1/cos(angle), and the smaller axis is lifted quickly as soon
			// as the stick moves off straight, which bends the push toward the diagonal.
			w := sqWeight((dx + dy) / 2)
			if s.Source == "custom" {
				dx, dy = dx*sqDz, dy*sqDz
			}
			ou *= sqOu
			ax, ay := math.Abs(x), math.Abs(y)
			big, small := math.Max(ax, ay), math.Min(ax, ay)
			if big > 1e-6 {
				t := small / big
				kb := 1 + (math.Sqrt(1+t*t)-1)*math.Pow(w, sqPow)
				ks := 1 + (sqSm+s.Corners/100*0.15)*(1-math.Exp(-t/sqTau))*w
				if ax >= ay {
					x, y = x*kb, y*ks
				} else {
					x, y = x*ks, y*kb
				}
			}
		}
		if s.Shape == "cross" && s.Source == "custom" {
			// Steam's Cross works on each axis on its own and does not pull the result back
			// into a circle, so diagonals can read well past 100% (fitted at deadzone 0 / max 88).
			ou0 := ou
			ou *= crOu
			ax, ay := math.Abs(x), math.Abs(y)
			big, small := math.Max(ax, ay), math.Min(ax, ay)
			if big > 1e-6 {
				ks := 1 + crC*sqWeight((dx+dy)/2)*clampF((big-crB0*ou0)/((crB1-crB0)*ou0), 0, 1)
				if ax >= ay {
					y = math.Copysign(small*ks, y)
				} else {
					x = math.Copysign(small*ks, x)
				}
			}
		}
		ox = math.Copysign(ramp(s, math.Abs(x), dx, ou), x)
		oy = math.Copysign(ramp(s, math.Abs(y), dy, ou), y)
	}
	if s.Snap > 0 { // a nearly straight push becomes perfectly straight
		lim := math.Tan(s.Snap * math.Pi / 180)
		m := math.Min(math.Hypot(ox, oy), 1)
		if math.Abs(ox) <= math.Abs(oy)*lim {
			ox, oy = 0, math.Copysign(m, oy)
		} else if math.Abs(oy) <= math.Abs(ox)*lim {
			ox, oy = math.Copysign(m, ox), 0
		}
	}
	ox, oy = clampF(ox*s.SensX/100, -1, 1), clampF(oy*s.SensY/100, -1, 1)
	if s.InvX {
		ox = -ox
	}
	if s.InvY {
		oy = -oy
	}
	return ox, oy
}

func trigOut(t *Trig, v float64) float64 {
	dz, ou := t.Inner/100, t.Outer/100
	if v <= dz {
		return 0
	}
	return clampF((v-dz)/(ou-dz), 0, 1)
}

const (
	btnUp   = 0x0001
	btnDown = 0x0002
	btnLeft = 0x0004
	btnRght = 0x0008
	btnBack = 0x0020
	btnRS   = 0x0080
)

var buttonBits = map[string]uint16{
	"up": btnUp, "down": btnDown, "left": btnLeft, "right": btnRght,
	"start": 0x0010, "back": btnBack, "ls": 0x0040, "rs": btnRS,
	"lb": 0x0100, "rb": 0x0200, "a": 0x1000, "b": 0x2000, "x": 0x4000, "y": 0x8000,
}

func remapButtons(c *Config, in uint16) uint16 {
	var out uint16
	for name, bit := range buttonBits {
		if in&bit == 0 {
			continue
		}
		to, ok := c.Remap[name]
		if !ok || to == name {
			out |= bit
		} else if b, ok := buttonBits[to]; ok {
			out |= b
		} // anything else (such as "none") drops the press
	}
	return out | in&0x0400 // guide passes through
}

// process applies the settings. The sticks must already be centred.
func process(c *Config, in State) State {
	o := in
	o.LX, o.LY = stickOut(&c.Left, in.LX, in.LY)
	o.RX, o.RY = stickOut(&c.Right, in.RX, in.RY)
	o.LT, o.RT = trigOut(&c.LT, in.LT), trigOut(&c.RT, in.RT)
	o.Buttons = remapButtons(c, in.Buttons)
	return o
}
