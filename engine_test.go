package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"testing"
	"time"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s: got %.4f want %.4f", name, got, want)
	}
}

func polar(m, deg float64) (float64, float64) {
	a := deg * math.Pi / 180
	return m * math.Cos(a), m * math.Sin(a)
}

// Steam Input, Square, deadzone 10 and max 88: a stick at 69% showed 90% output.
func TestSquareMatchesSteamReading(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Inner, s.Outer = "square", 10, 88
	x, y := polar(0.69, 34.8)
	ox, oy := stickOut(&s, x, y)
	near(t, "translated output", math.Hypot(ox, oy), 0.90, 0.03)
}

func TestCircleIsRadial(t *testing.T) {
	s := defaultStick()
	s.Inner, s.Outer = 10, 88
	x, y := polar(0.69, 34.8)
	ox, oy := stickOut(&s, x, y)
	near(t, "radial output", math.Hypot(ox, oy), (0.69-0.10)/0.78, 1e-9)
	ox, oy = stickOut(&s, 0.05, 0.05)
	near(t, "inside deadzone", math.Hypot(ox, oy), 0, 0)
}

func TestSquareCornersAndCross(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Outer = "square", 88
	x, y := polar(1, 45)
	ox, oy := stickOut(&s, x, y)
	near(t, "square corner x", ox, 1, 1e-9)
	near(t, "square corner y", oy, 1, 1e-9)
	s.Shape = "cross"
	ox, oy = stickOut(&s, x, y)
	if ox > 1+1e-9 || oy > 1+1e-9 {
		t.Error("cross axes must stay within 100%", ox, oy)
	}
	ox, _ = stickOut(&s, 0.05, 0.9) // inside the left-right band
	near(t, "cross dead band", ox, 0, 0)
}

func TestSourceAndAdvanced(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Source = "cross", "off"
	ox, _ := stickOut(&s, 0.04, 0.9)
	near(t, "off has no deadzone", ox, 0.04, 1e-9)
	s.Source = "standard"
	ox, _ = stickOut(&s, 0.07, 0.9)
	near(t, "standard is 8%", ox, 0, 0)
	s.Source, s.Adv, s.DzX, s.DzY = "custom", true, 15, 34
	ox, oy := stickOut(&s, 0.3, 0.3)
	if ox <= 0 || oy != 0 {
		t.Errorf("yaw 15 passes, pitch 34 blocks: got %.3f %.3f", ox, oy)
	}
}

func TestModeSnapSensInvert(t *testing.T) {
	s := defaultStick()
	s.Inner, s.Mode = 20, "jump"
	ox, _ := stickOut(&s, 0.5, 0)
	near(t, "jump to true position", ox, 0.5, 1e-9)
	s.Mode, s.Snap = "smooth", 6
	ox, oy := stickOut(&s, 0.3, -0.9)
	if ox == 0 {
		t.Error("a clearly diagonal push must not snap")
	}
	ox, oy = stickOut(&s, 0.03, -0.9)
	near(t, "snapped x", ox, 0, 0)
	if oy >= 0 {
		t.Error("snapped y keeps its sign")
	}
	s.Snap, s.SensX, s.InvX = 0, 200, true
	ox, _ = stickOut(&s, 0.5, 0)
	near(t, "sensitivity and invert", ox, -0.75, 1e-9) // (0.5-0.2)/0.8 doubled, then flipped
}

func TestOldSettingsStillLoad(t *testing.T) {
	old := `{"left":{"shape":"square","inner":15,"outer":88,"anti":0,"corners":100,"curve":"linear","pts":[25,50,75]},
	"right":{"shape":"circle","inner":10,"outer":100,"anti":0,"curve":"relaxed","pts":[25,50,75]},
	"lt":{"inner":0,"outer":100},"rt":{"inner":5,"outer":90},"pollHz":4000,"bypass":false,"source":1,"remap":{"a":"b"}}`
	c := defaultConfig()
	if err := json.Unmarshal([]byte(old), &c); err != nil {
		t.Fatal(err)
	}
	c.fix()
	if c.Left.Shape != "square" || c.Left.Inner != 15 || c.Right.Curve != "relaxed" || c.PollHz != 4000 || c.Source != 1 || c.Remap["a"] != "b" {
		t.Errorf("old values lost: %+v", c)
	}
	if c.Left.Source != "custom" || c.Left.SensX != 100 || c.Left.Mode != "smooth" {
		t.Errorf("new fields should take defaults: %+v", c.Left)
	}
}

func TestSnapback(t *testing.T) {
	var sb snapback
	now := time.Now()
	sb.filter(now, 0.9, 0, true) // pushed right
	x, _ := sb.filter(now.Add(30*time.Millisecond), -0.2, 0, true)
	near(t, "bounce hidden", x, 0, 0)
	x, _ = sb.filter(now.Add(400*time.Millisecond), -0.2, 0, true)
	near(t, "later real push kept", x, -0.2, 0)
	x, _ = sb.filter(now.Add(30*time.Millisecond), -0.2, 0, false)
	near(t, "off keeps everything", x, -0.2, 0)
}

func TestProfilesAndShortcuts(t *testing.T) {
	a := &App{cfg: defaultConfig()}
	mine := defaultSettings()
	mine.Left.Shape, mine.PollHz = "square", 500
	a.cfg.Profiles = []Profile{{Name: "Fast", Settings: mine}}
	a.cfg.Left.Shape = "cross"
	if a.loadProfile("Nope") {
		t.Error("unknown profile must not load")
	}
	if !a.loadProfile("Fast") || a.cfg.Left.Shape != "square" || a.cfg.PollHz != 500 {
		t.Error("profile did not load")
	}
	if len(a.cfg.Profiles) != 1 {
		t.Error("profiles must survive loading one")
	}
	if a.live.Rev == 0 {
		t.Error("revision must change so the page refreshes")
	}
	a.toggleBypass()
	if !a.cfg.Bypass {
		t.Error("bypass did not toggle")
	}
}

func TestFixKeepsThingsSane(t *testing.T) {
	c := defaultConfig()
	c.Left.Inner, c.Left.Outer, c.Left.SensX, c.PollHz, c.Source = 90, 10, 900, 3, 9
	for i := 0; i < 60; i++ {
		c.Profiles = append(c.Profiles, Profile{Name: "  p  ", Settings: defaultSettings()})
	}
	c.fix()
	if c.Left.Outer <= c.Left.Inner || c.Left.SensX != 100 || c.PollHz != 1000 || c.Source != -1 || len(c.Profiles) != 40 || c.Profiles[0].Name != "p" {
		t.Errorf("fix left bad values: %+v", c)
	}
}

// Steam Input, Square, deadzone 15 and max 80: readings taken from a screen recording
// (physical size, angle in degrees, translated output).
func TestSteamSquare15x80(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Inner, s.Outer = "square", 15, 80
	for _, c := range [][3]float64{{0.45, 282, 0.45}, {0.53, 193, 0.58}, {0.57, 207, 0.64}, {0.59, 259, 0.68}, {0.63, 148, 0.78}, {0.7, 140, 1.02}, {0.83, 19, 1.03}, {0.94, 350, 1}, {1, 271, 1}, {1.02, 190, 1}, {1.04, 332, 1.24}, {1.06, 289, 1.08}, {1.08, 159, 1.12}, {1.11, 26, 1.23}} {
		x, y := polar(c[0], c[1])
		ox, oy := stickOut(&s, x, y)
		near(t, "15/80 reading", math.Hypot(ox, oy), c[2], 0.03)
	}
	x, y := polar(1.13, 45) // a full diagonal reads 141%
	ox, oy := stickOut(&s, x, y)
	near(t, "15/80 full diagonal", math.Hypot(ox, oy), 1.414, 0.005)
}

// Steam Input, Square, deadzone 0 and max 80 (the setting played on): readings taken
// from a screen recording (physical size, angle in degrees, translated output).
func TestSteamSquare0x80(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Inner, s.Outer = "square", 0, 80
	for _, c := range [][3]float64{{0.12, 131, 0.21}, {0.31, 323, 0.52}, {0.33, 283, 0.45}, {0.4, 156, 0.57}, {0.42, 217, 0.71}, {0.48, 329, 0.77}, {0.51, 124, 0.82}, {0.53, 210, 0.83}, {0.6, 7, 0.77}, {1, 1, 1}, {1.01, 171, 1.03}, {1.03, 166, 1.08}, {1.06, 109, 1.16}, {1.07, 340, 1.19}, {1.08, 327, 1.41}, {1.09, 335, 1.29}} {
		x, y := polar(c[0], c[1])
		ox, oy := stickOut(&s, x, y)
		near(t, "0/80 reading", math.Hypot(ox, oy), c[2], 0.03)
	}
	for _, c := range [][2]float64{{0.33, 0.42}, {0.55, 0.70}, {0.67, 0.86}} { // straight pushes
		x, y := polar(c[0], 0)
		ox, oy := stickOut(&s, x, y)
		near(t, "0/80 straight", math.Hypot(ox, oy), c[1], 0.012)
	}
	x, y := polar(1.13, 45)
	ox, oy := stickOut(&s, x, y)
	near(t, "0/80 full diagonal", math.Hypot(ox, oy), 1.414, 0.005)
}

func TestSteamSquareReadings(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Inner, s.Outer = "square", 10, 88
	for _, c := range []struct{ deg, want float64 }{{0, 0.77}, {35, 0.90}, {45, 0.95}} {
		x, y := polar(0.69, c.deg)
		ox, oy := stickOut(&s, x, y)
		near(t, "steam square reading", math.Hypot(ox, oy), c.want, 0.03)
	}
	x, y := polar(1, 45)
	ox, oy := stickOut(&s, x, y)
	near(t, "full diagonal x", ox, 1, 1e-9)
	near(t, "full diagonal y", oy, 1, 1e-9)
}

func TestVersionNewer(t *testing.T) {
	if !versionNewer("v1.10.0", "v1.9.5") || versionNewer("v1.0.0", "v1.0.0") || versionNewer("v0.9.0", "v1.0.0") {
		t.Error("version compare wrong")
	}
}

func TestStall(t *testing.T) {
	s := defaultStick()
	s.Inner = 10
	x, _ := stickOut(&s, 0.20, 0) // a small wobble is outside the normal deadzone
	if x <= 0 {
		t.Fatalf("normal deadzone should let 20%% through, got %v", x)
	}
	b := s
	stallStick(&b, 15)
	if x, _ = stickOut(&b, 0.20, 0); x != 0 {
		t.Fatalf("raised deadzone (25%%) should block 20%%, got %v", x)
	}
	if x, _ = stickOut(&b, 1, 0); x < 0.99 {
		t.Fatalf("a full push must still reach full output, got %v", x)
	}
	if s.Inner != 10 {
		t.Fatal("the original settings must not change")
	}
	o := defaultStick()
	o.Source, o.Adv, o.Outer = "off", true, 100
	stallStick(&o, 15)
	if o.Source != "custom" || o.Inner != 15 || o.Adv {
		t.Fatalf("off source: %+v", o)
	}
	z := Stall{}
	if z.button() != "a" || z.extra() != 15 || z.ms() != 150 {
		t.Fatal("empty stall settings should fall back to defaults")
	}
}

func TestParseGaming(t *testing.T) {
	js := `[{"friendlyName":"GameSir Tarantula Pro","devices":[{"deviceInstancePath":"HID\\VID_3537&PID_1010\\7&1&0&0000","baseContainerDeviceInstancePath":"USB\\VID_3537&PID_1010\\ABC","xusbDeviceInstancePath":"USB\\VID_3537&PID_1010&IG_00\\X","present":true}]},
	{"friendlyName":"Old pad","devices":[{"deviceInstancePath":"HID\\X","present":false}]}]`
	d := parseGaming(js)
	if len(d) != 1 || len(d[0].Paths) != 3 || !d[0].Guess || d[0].ID != d[0].Paths[0] {
		t.Errorf("parse: %+v", d)
	}
}
func fakeSnap() *HidSnap {
	return &HidSnap{Btn: map[uint32]bool{}, Val: map[uint32]int32{}, Rng: map[uint32][2]int32{}}
}

func TestHidLearnAndState(t *testing.T) {
	ax, hat, btn := hkey(1, 0x30), uint32(hatKey), hkey(9, 14)
	s := fakeSnap()
	s.Rng[ax], s.Rng[hat] = [2]int32{0, 255}, [2]int32{0, 7}
	s.Val[ax], s.Val[hat] = 128, 8 // hat idle
	t0 := time.Now()
	run := func(ctl string, press func()) *HidSrc {
		l := newHidLearner(ctl, t0)
		l.feed(t0, s)
		l.feed(t0.Add(300*time.Millisecond), s)
		press()
		var got *HidSrc
		for ms := 700; ms < 1400 && got == nil; ms += 50 {
			got = l.feed(t0.Add(time.Duration(ms)*time.Millisecond), s)
		}
		return got
	}
	if g := run("lxr", func() { s.Val[ax] = 250 }); g == nil || g.K != "axis" || g.Key != ax || g.Dir != 1 {
		t.Fatalf("axis learn: %+v", g)
	}
	s.Val[ax] = 128
	if g := run("a", func() { s.Btn[btn] = true }); g == nil || g.K != "btn" || g.Key != btn {
		t.Fatalf("button learn: %+v", g)
	}
	s.Btn[btn] = false
	if g := run("up", func() { s.Val[hat] = 0 }); g == nil || g.K != "hat" || g.Hat != 0 {
		t.Fatalf("hat learn: %+v", g)
	}
	if g := run("a", func() {}); g != nil {
		t.Fatal("nothing pressed should not learn")
	}
	m := map[string]HidSrc{"lxr": {K: "axis", Key: ax, Dir: 1}, "a": {K: "btn", Key: btn}, "up": {K: "hat", Key: hat, Hat: 0},
		"right": {K: "hat", Key: hat, Hat: 2}, "l4": {K: "btn", Key: hkey(9, 20)}}
	s.Val[ax], s.Val[hat] = 255, 1 // stick right, hat up-right
	s.Btn[btn], s.Btn[hkey(9, 20)] = true, true
	o := hidState(m, s)
	if o.LX < 0.99 || o.Buttons&0x1000 == 0 || o.Buttons&btnUp == 0 || o.Buttons&btnRght == 0 || o.Extra != 1 {
		t.Errorf("state wrong: %+v", o)
	}
	s.Val[hat] = 8
	if hidState(m, s).Buttons&(btnUp|btnRght) != 0 {
		t.Error("idle hat must press nothing")
	}
}

func TestDualSense(t *testing.T) {
	ds5 := make([]byte, 64)
	ds5[0], ds5[1], ds5[2], ds5[3], ds5[4] = 1, 255, 0, 128, 128
	ds5[5], ds5[6] = 255, 0
	ds5[8] = 0x28 | 0x80 // cross + triangle, D-pad released
	ds5[9] = 0x01 | 0x20 // L1 + Options
	s := dsState(ds5, 5)
	if s.LX < 0.99 || s.LY < 0.99 || s.LT != 1 || s.RT != 0 {
		t.Fatalf("DualSense sticks or triggers wrong: %+v", s)
	}
	if s.Buttons != buttonBits["a"]|buttonBits["y"]|buttonBits["lb"]|buttonBits["start"] {
		t.Fatalf("DualSense buttons wrong: %#x", s.Buttons)
	}
	ds5[8] = 0x22 // cross + D-pad right
	if s = dsState(ds5, 5); s.Buttons&btnRght == 0 || s.Buttons&btnUp != 0 {
		t.Fatalf("D-pad hat wrong: %#x", s.Buttons)
	}
	ds4 := make([]byte, 64)
	ds4[0], ds4[1], ds4[2], ds4[3], ds4[4] = 1, 0, 255, 128, 128
	ds4[5] = 0x48 // circle, hat released
	ds4[6] = 0x80 // R3
	ds4[8], ds4[9] = 0, 255
	s = dsState(ds4, 4)
	if s.LX > -0.99 || s.LY > -0.99 || s.RT != 1 || s.Buttons != buttonBits["b"]|buttonBits["rs"] {
		t.Fatalf("DualShock 4 wrong: %+v", s)
	}
	if dsState([]byte{2, 0}, 5) != (State{}) || dsKind(0x054C, 0x0CE6) != 5 || dsKind(0x3537, 0x10FF) != 0 {
		t.Fatal("kind or short report handling wrong")
	}
}

// Steam Input, Cross, deadzone 0 and max 88: (physical size, angle, translated output)
// readings from a screen recording. Cross may read well past 100% on diagonals.
func TestSteamCross0x88(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Inner, s.Outer = "cross", 0, 88
	for _, c := range [][3]float64{{0.16, 189, 0.18}, {0.3, 299, 0.34}, {0.37, 163, 0.43}, {0.4, 343, 0.46}, {0.45, 238, 0.52}, {0.49, 19, 0.57}, {0.59, 169, 0.68}, {1, 5, 1.01}, {1.01, 173, 1.01}, {1.03, 261, 1.04}, {1.06, 195, 1.08}, {1.08, 233, 1.25}, {1.1, 69, 1.15}, {1.11, 112, 1.15}} {
		x, y := polar(c[0], c[1])
		ox, oy := stickOut(&s, x, y)
		if d := math.Abs(math.Hypot(ox, oy) - c[2]); d > 0.05 {
			t.Errorf("cross %v: got %.3f", c, math.Hypot(ox, oy))
		}
	}
}

func TestDS4Report(t *testing.T) {
	r := ds4Report(State{})
	if r[0] != 128 && r[0] != 127 || binary.LittleEndian.Uint16(r[4:]) != 8 {
		t.Errorf("neutral: %v", r)
	}
	r = ds4Report(State{LX: 1, LY: 1, RY: -1, LT: 1, Buttons: btnUp | btnRght | 0x1000 | 0x0100 | 0x0010})
	btn := binary.LittleEndian.Uint16(r[4:])
	if r[0] != 255 || r[1] != 0 || r[3] != 255 || r[7] != 255 {
		t.Errorf("axes: %v", r)
	}
	if btn&0xF != 1 || btn&0x20 == 0 || btn&0x100 == 0 || btn&0x2000 == 0 || btn&0x400 == 0 {
		t.Errorf("buttons: %#x", btn)
	}
}

func TestCustomCurve(t *testing.T) {
	s := defaultStick()
	s.Curve = "custom"
	s.CPts = []CPoint{{80, 10}, {20, 60}, {20.05, 70}, {0, 5}, {50, 50}, {150, 20}}
	s.fix()
	if len(s.CPts) != 3 || s.CPts[0].X != 20 || s.CPts[1].X != 50 || s.CPts[2].X != 80 {
		t.Fatalf("points not cleaned: %+v", s.CPts)
	}
	near(t, "at 0", curveFn(&s, 0), 0, 1e-9)
	near(t, "at 20", curveFn(&s, 0.2), 0.6, 1e-9)
	near(t, "halfway to 50", curveFn(&s, 0.35), 0.55, 1e-9)
	near(t, "at 80", curveFn(&s, 0.8), 0.1, 1e-9)
	near(t, "at 90", curveFn(&s, 0.9), 0.55, 1e-9)
	near(t, "at 100", curveFn(&s, 1), 1, 1e-9)
	// an old three-point curve is upgraded
	o := defaultStick()
	o.Curve, o.Pts = "custom", [3]float64{30, 60, 90}
	o.fix()
	if len(o.CPts) != 3 || o.CPts[2].Y != 90 {
		t.Errorf("upgrade: %+v", o.CPts)
	}
}
