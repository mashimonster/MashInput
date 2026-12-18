package main

import (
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
	near(t, "translated output", math.Hypot(ox, oy), 0.90, 0.012)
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
	if math.Hypot(ox, oy) > 1+1e-9 {
		t.Error("cross must stay inside the round gate", ox, oy)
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
	if c.Left.Shape != "square" || c.Left.Inner != 15 || c.Right.Curve != "relaxed" || c.PollHz != 4000 || c.Source != 1 || c.Binds["a"].To[0] != "b" {
		t.Errorf("old values lost: %+v", c)
	}
	if c.Left.Source != "custom" || c.Left.SensX != 100 || c.Left.Mode != "smooth" {
		t.Errorf("new fields should take defaults: %+v", c.Left)
	}
}

func TestDelayLine(t *testing.T) {
	var d delayLine
	start := time.Now()
	d.apply(start, State{LX: 0.5, Buttons: btnBack}, Delay{})
	cfg := Delay{Left: 20}
	got := d.apply(start.Add(10*time.Millisecond), State{LX: 1, Buttons: 0x1000}, cfg)
	near(t, "too early, nothing sent", got.LX, 0, 0)
	if got.Buttons != 0x1000 {
		t.Error("buttons have no delay and pass at once")
	}
	got = d.apply(start.Add(30*time.Millisecond), State{LX: 1}, cfg)
	near(t, "after 20ms the sample from 10ms shows", got.LX, 1, 0) // sample at +10ms is 20ms old
	if g := d.apply(start.Add(31*time.Millisecond), State{LX: 0.2}, Delay{}); g.LX != 0.2 {
		t.Error("no delay returns the newest sample")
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
	c.Left.Inner, c.Left.Outer, c.Left.SensX, c.Delay.Left, c.PollHz, c.Source = 90, 10, 900, 500, 3, 9
	for i := 0; i < 60; i++ {
		c.Profiles = append(c.Profiles, Profile{Name: "  p  ", Settings: defaultSettings()})
	}
	c.fix()
	if c.Left.Outer <= c.Left.Inner || c.Left.SensX != 200 || c.Delay.Left != 100 || c.PollHz != 1000 || c.Source != -1 || len(c.Profiles) != 40 || c.Profiles[0].Name != "p" {
		t.Errorf("fix left bad values: %+v", c)
	}
}

func TestSteamSquareReadings(t *testing.T) {
	s := defaultStick()
	s.Shape, s.Inner, s.Outer = "square", 10, 88
	for _, c := range []struct{ deg, want float64 }{{0, 0.77}, {35, 0.90}, {45, 0.95}} {
		x, y := polar(0.69, c.deg)
		ox, oy := stickOut(&s, x, y)
		near(t, "steam square reading", math.Hypot(ox, oy), c.want, 0.012)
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

func TestBinds(t *testing.T) {
	c := defaultConfig()
	c.Binds["a"] = Bind{To: []string{"b", "x", "y", "lb"}} // only 3 are kept
	c.Binds["x"] = Bind{To: []string{"none"}}
	c.Binds["lt"] = Bind{To: []string{"a"}}
	c.Binds["rb"] = Bind{To: []string{"rb"}, Turbo: 10}
	c.fix()
	if len(c.Binds["a"].To) != 3 {
		t.Fatal("multi-map limit", c.Binds["a"])
	}
	if _, ok := c.Binds["rb"]; !ok {
		t.Fatal("turbo bind must be kept")
	}
	var fx fxState
	t0 := time.Now()
	in := State{Buttons: 0x1000 | 0x4000, LT: 1}
	o := fx.apply(&c, t0, in, in)
	if o.Buttons != 0xf000 || o.LT != 0 { // A sends B, X, Y; LT sends A; X itself is disabled
		t.Errorf("mapping wrong: %x lt=%v", o.Buttons, o.LT)
	}
	if o = fx.apply(&c, t0, State{Buttons: 0x4000}, State{Buttons: 0x4000}); o.Buttons != 0 {
		t.Errorf("disabled button leaked: %x", o.Buttons)
	}
	// turbo: on at start, off half a period later
	in = State{Buttons: 0x0200}
	if fx.apply(&c, t0, in, in).Buttons&0x0200 == 0 {
		t.Error("turbo should start pressed")
	}
	if fx.apply(&c, t0.Add(60*time.Millisecond), in, in).Buttons&0x0200 != 0 {
		t.Error("turbo should release after half a period")
	}
	// continuous: press toggles on, release keeps it, next press toggles off
	c.Binds["y"] = Bind{To: []string{"y"}, Cont: true}
	press, rel := State{Buttons: 0x8000}, State{}
	if fx.apply(&c, t0, press, press).Buttons&0x8000 == 0 {
		t.Error("cont on")
	}
	if fx.apply(&c, t0, rel, rel).Buttons&0x8000 == 0 {
		t.Error("cont should hold after release")
	}
	fx.apply(&c, t0, press, press)
	if fx.apply(&c, t0, rel, rel).Buttons&0x8000 != 0 {
		t.Error("cont off")
	}
}

func TestSwapAndLock(t *testing.T) {
	c := defaultConfig()
	c.SwapDpad = true
	var fx fxState
	o := fx.apply(&c, time.Now(), State{Buttons: btnUp}, State{LX: -0.9})
	if o.LY != 1 || o.Buttons&btnLeft == 0 || o.Buttons&btnUp != 0 {
		t.Errorf("swap wrong: %+v", o)
	}
	c.SwapDpad, c.DpadLock = false, true
	fx.reset()
	now := time.Now()
	fx.apply(&c, now, State{Buttons: btnLeft}, State{})
	o = fx.apply(&c, now, State{Buttons: btnLeft | btnUp}, State{})
	if o.Buttons&btnLeft == 0 || o.Buttons&btnUp != 0 {
		t.Errorf("lock should keep the first axis: %x", o.Buttons)
	}
}
