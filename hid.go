package main

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Raw HID input is for pads in DInput mode. It lets MashInput see every
// button the pad has (paddles, extra buttons), which XInput hides. Nothing
// about the layout is assumed: each control is learned by pressing it.

type HidSnap struct {
	DS  int    // 5 = DualSense, 4 = DualShock 4: Raw holds the whole report and the layout is built in
	Raw []byte // newest raw report, only kept for the built-in pads
	Btn map[uint32]bool
	Val map[uint32]int32
	Rng map[uint32][2]int32
}

func hkey(page, usage uint16) uint32 { return uint32(page)<<16 | uint32(usage) }

const hatKey = 0x01<<16 | 0x39

// HidSrc is where one control comes from.
type HidSrc struct {
	K   string `json:"k"`   // btn, axis or hat
	Key uint32 `json:"key"` // usage page << 16 | usage
	Dir int    `json:"dir"` // axis: +1 or -1, the direction of the push
	Hat int    `json:"hat"` // hat: position (0..7) of this D-pad direction
}

type InputCfg struct {
	Mode   string            `json:"mode"` // xinput or hid
	Device string            `json:"device"`
	Map    map[string]HidSrc `json:"map"`
}

func (i *InputCfg) fix() {
	if i.Mode != "hid" {
		i.Mode = "xinput"
	}
	if len(i.Device) > 400 {
		i.Device = ""
	}
	if i.Map == nil {
		i.Map = map[string]HidSrc{}
	}
}

// Control names, in the order the Controller menu lists them.
var hidControls = []string{"lxr", "lyu", "rxr", "ryu", "lt", "rt", "a", "b", "x", "y", "lb", "rb", "ls", "rs", "back", "start", "up", "down", "left", "right",
	"l4", "r4", "e1", "e2", "e3", "e4", "e5", "e6"}

func validControl(n string) bool {
	for _, c := range hidControls {
		if c == n {
			return true
		}
	}
	return false
}

var extraNames = []string{"l4", "r4", "e1", "e2", "e3", "e4", "e5", "e6"}

func axisNorm(s *HidSnap, src HidSrc) float64 {
	r, ok := s.Rng[src.Key]
	if !ok || r[1] <= r[0] {
		return 0
	}
	mid, half := float64(r[0]+r[1])/2, float64(r[1]-r[0])/2
	d := src.Dir
	if d == 0 {
		d = 1
	}
	return math.Max(-1, math.Min(1, (float64(s.Val[src.Key])-mid)/half*float64(d)))
}

func trigNorm(s *HidSnap, src HidSrc) float64 {
	switch src.K {
	case "btn":
		if s.Btn[src.Key] {
			return 1
		}
	case "axis":
		r, ok := s.Rng[src.Key]
		if !ok || r[1] <= r[0] {
			return 0
		}
		t := float64(s.Val[src.Key]-r[0]) / float64(r[1]-r[0])
		if src.Dir < 0 {
			t = 1 - t
		}
		return math.Max(0, math.Min(1, t))
	}
	return 0
}

func hatHit(s *HidSnap, src HidSrc) bool {
	v, ok := s.Val[src.Key]
	r := s.Rng[src.Key]
	if !ok || v < r[0] || v > r[1] {
		return false
	}
	n := int(r[1] - r[0] + 1)
	p := int(v - r[0])
	d := (p - src.Hat + n) % n
	if n == 8 {
		return d == 0 || d == 1 || d == 7 // the two diagonals next to it count too
	}
	return d == 0
}

func hidPressed(s *HidSnap, src HidSrc) bool {
	switch src.K {
	case "btn":
		return s.Btn[src.Key]
	case "hat":
		return hatHit(s, src)
	case "axis":
		return trigNorm(s, src) > 0.5
	}
	return false
}

// hidState turns a snapshot into the same State XInput would give.
func hidState(m map[string]HidSrc, s *HidSnap) State {
	if s.DS != 0 {
		return dsState(s.Raw, s.DS)
	}
	var o State
	st := func(n string) float64 {
		if src, ok := m[n]; ok && src.K == "axis" {
			return axisNorm(s, src)
		}
		return 0
	}
	o.LX, o.LY, o.RX, o.RY = st("lxr"), st("lyu"), st("rxr"), st("ryu")
	if src, ok := m["lt"]; ok {
		o.LT = trigNorm(s, src)
	}
	if src, ok := m["rt"]; ok {
		o.RT = trigNorm(s, src)
	}
	for n, bit := range buttonBits {
		if n == "lt" || n == "rt" {
			continue
		}
		if src, ok := m[n]; ok && hidPressed(s, src) {
			o.Buttons |= bit
		}
	}
	for i, n := range extraNames {
		if src, ok := m[n]; ok && hidPressed(s, src) {
			o.Extra |= 1 << uint(i)
		}
	}
	return o
}

func keyLabel(k uint32) string {
	page, u := uint16(k>>16), uint16(k)
	switch {
	case page == 0xFF00:
		return fmt.Sprintf("bytes %d-%d", u, u+1)
	case page == 9:
		return fmt.Sprintf("Button %d", u)
	case page == 1:
		names := map[uint16]string{0x30: "X axis", 0x31: "Y axis", 0x32: "Z axis", 0x33: "Rx axis", 0x34: "Ry axis", 0x35: "Rz axis", 0x36: "Slider", 0x37: "Dial", 0x38: "Wheel", 0x39: "D-pad hat"}
		if n, ok := names[u]; ok {
			return n
		}
	}
	return fmt.Sprintf("page %X usage %X", page, u)
}

func (s HidSrc) Label() string {
	switch s.K {
	case "axis":
		sign := "+"
		if s.Dir < 0 {
			sign = "-"
		}
		return keyLabel(s.Key) + " (" + sign + ")"
	case "hat":
		return "D-pad hat, position " + fmt.Sprint(s.Hat)
	}
	return keyLabel(s.Key)
}

// ---- learning ----

type hidLearner struct {
	control  string
	started  time.Time
	rest     map[uint32]int32
	restBtn  map[uint32]bool
	noise    map[uint32]int32
	found    *HidSrc
	foundAt  time.Time
	bestAxis float64
	State    string // rest, waiting, done, timeout
	Result   string
}

const (
	learnRest    = 600 * time.Millisecond
	learnTimeout = 8 * time.Second
	learnSettle  = 300 * time.Millisecond
)

func newHidLearner(control string, now time.Time) *hidLearner {
	return &hidLearner{control: control, started: now, State: "rest", noise: map[uint32]int32{}}
}

func ctlKinds(c string) (axis, btn, hat bool) {
	switch c {
	case "lxr", "lyu", "rxr", "ryu":
		return true, false, false
	case "lt", "rt":
		return true, true, false
	case "up", "down", "left", "right":
		return false, true, true
	}
	return false, true, false
}

func iabs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// feed looks at one snapshot. It returns the finished source once, when learning completes.
func (l *hidLearner) feed(now time.Time, s *HidSnap) *HidSrc {
	if l.State == "done" || l.State == "timeout" {
		return nil
	}
	if l.rest == nil {
		l.rest, l.restBtn = map[uint32]int32{}, map[uint32]bool{}
		for k, v := range s.Val {
			l.rest[k] = v
		}
		for k, v := range s.Btn {
			l.restBtn[k] = v
		}
	}
	if now.Sub(l.started) < learnRest { // stay still: measure how much the values wobble
		for k, v := range s.Val {
			if d := iabs(v - l.rest[k]); d > l.noise[k] {
				l.noise[k] = d
			}
		}
		return nil
	}
	l.State = "waiting"
	if now.Sub(l.started) > learnTimeout && l.found == nil {
		l.State, l.Result = "timeout", "Nothing was pressed"
		return nil
	}
	wantAxis, wantBtn, wantHat := ctlKinds(l.control)
	keys := make([]uint32, 0, len(s.Val))
	for k := range s.Val {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		v, r := s.Val[k], s.Rng[k]
		if _, seen := l.rest[k]; !seen {
			l.rest[k] = v // first time this value is seen: that is its rest position
			continue
		}
		span := float64(r[1] - r[0])
		if span <= 0 {
			continue
		}
		if k == hatKey {
			if wantHat && v >= r[0] && v <= r[1] && (l.rest[k] < r[0] || l.rest[k] > r[1]) && l.found == nil {
				l.found, l.foundAt = &HidSrc{K: "hat", Key: k, Hat: int(v - r[0])}, now
			}
			continue
		}
		if !wantAxis {
			continue
		}
		d := v - l.rest[k]
		thr := math.Max(float64(l.noise[k])*3, span*0.35)
		if float64(iabs(d)) > thr {
			if sc := float64(iabs(d)) / span; sc > l.bestAxis && (l.found == nil || l.found.K == "axis") {
				dir := 1
				if d < 0 {
					dir = -1
				}
				l.bestAxis = sc
				if l.found == nil {
					l.foundAt = now
				}
				l.found = &HidSrc{K: "axis", Key: k, Dir: dir}
			}
		}
	}
	if wantBtn && (l.found == nil || l.found.K == "axis" && l.control != "lt" && l.control != "rt") {
		bk := make([]uint32, 0, len(s.Btn))
		for k, down := range s.Btn {
			if down && !l.restBtn[k] {
				bk = append(bk, k)
			}
		}
		sort.Slice(bk, func(i, j int) bool { return bk[i] < bk[j] })
		if len(bk) > 0 && l.found == nil {
			l.found, l.foundAt = &HidSrc{K: "btn", Key: bk[0]}, now
		}
	}
	if l.found != nil && now.Sub(l.foundAt) >= learnSettle {
		l.State, l.Result = "done", l.found.Label()
		return l.found
	}
	return nil
}

// ---- shared reader state (filled by the Windows reader) ----

type hidShared struct {
	mu      sync.Mutex
	snap    HidSnap
	have    bool
	name    string
	path    string
	info    string
	lastErr string
	lrn     *hidLearner
	onDone  func(control string, src HidSrc)
}

var hid hidShared
var hidSeq atomic.Uint32

// hidWith gives fn the newest snapshot, if a pad is open.
func hidWith(fn func(*HidSnap)) bool {
	hid.mu.Lock()
	defer hid.mu.Unlock()
	if !hid.have {
		return false
	}
	fn(&hid.snap)
	return true
}

// hidPublish is called by the reader after every report.
func hidPublish() {
	hidSeq.Add(1)
	hid.mu.Lock()
	var done *HidSrc
	var ctl string
	if hid.lrn != nil {
		done = hid.lrn.feed(time.Now(), &hid.snap)
		ctl = hid.lrn.control
	}
	cb := hid.onDone
	hid.mu.Unlock()
	if done != nil && cb != nil {
		cb(ctl, *done)
	}
}

type HidStatus struct {
	Open     bool      `json:"open"`
	Name     string    `json:"name"`
	Learning string    `json:"learning"`
	LState   string    `json:"lstate"`
	Result   string    `json:"result"`
	Info     string    `json:"info"`
	Builtin  bool      `json:"builtin"`
	Reports  uint32    `json:"reports"`
	Changes  uint32    `json:"changes"`
	Dump     string    `json:"dump"`
	LastErr  string    `json:"lastErr"`
	Pressed  []string  `json:"pressed"`
	Axes     []HidAxis `json:"axes"`
}

type HidAxis struct {
	N string  `json:"n"`
	V float64 `json:"v"`
}

func hidStatus() HidStatus {
	hid.mu.Lock()
	defer hid.mu.Unlock()
	st := HidStatus{Open: hid.have, Name: hid.name, Info: hid.info, Builtin: hid.snap.DS != 0, Reports: hidSeq.Load(), Changes: rawChanges, Dump: rawDump, LastErr: hid.lastErr, Pressed: []string{}, Axes: []HidAxis{}}
	if hid.lrn != nil {
		if (hid.lrn.State == "rest" || hid.lrn.State == "waiting") && hid.lrn.found == nil {
			if el := time.Since(hid.lrn.started); el > learnRest && hid.lrn.State == "rest" {
				hid.lrn.State = "waiting" // the pad stays quiet while nothing moves, so the clock runs here
			}
			if time.Since(hid.lrn.started) > learnTimeout {
				hid.lrn.State, hid.lrn.Result = "timeout", "Nothing was pressed"
			}
		}
		st.Learning, st.LState, st.Result = hid.lrn.control, hid.lrn.State, hid.lrn.Result
	}
	if !hid.have {
		return st
	}
	if hid.snap.DS != 0 { // built-in layout: show what the pad is doing in plain names
		d := dsState(hid.snap.Raw, hid.snap.DS)
		for _, n := range []string{"a", "b", "x", "y", "lb", "rb", "back", "start", "ls", "rs", "up", "down", "left", "right"} {
			if d.Buttons&buttonBits[n] != 0 {
				st.Pressed = append(st.Pressed, n)
			}
		}
		r2 := func(v float64) float64 { return math.Round(v*100) / 100 }
		st.Axes = []HidAxis{{"Left X", r2(d.LX)}, {"Left Y", r2(d.LY)}, {"Right X", r2(d.RX)}, {"Right Y", r2(d.RY)}, {"L2", r2(d.LT)}, {"R2", r2(d.RT)}}
		return st
	}
	bk := []uint32{}
	for k, d := range hid.snap.Btn {
		if d {
			bk = append(bk, k)
		}
	}
	sort.Slice(bk, func(i, j int) bool { return bk[i] < bk[j] })
	for _, k := range bk {
		st.Pressed = append(st.Pressed, keyLabel(k))
	}
	vk := []uint32{}
	for k := range hid.snap.Val {
		vk = append(vk, k)
	}
	sort.Slice(vk, func(i, j int) bool { return vk[i] < vk[j] })
	for _, k := range vk {
		r := hid.snap.Rng[k]
		if k == hatKey || r[1] <= r[0] {
			continue
		}
		v := (float64(hid.snap.Val[k]) - float64(r[0]+r[1])/2) / (float64(r[1]-r[0]) / 2)
		st.Axes = append(st.Axes, HidAxis{keyLabel(k), math.Round(v*100) / 100})
	}
	return st
}

func hidStartLearn(control string) bool {
	if !validControl(control) {
		return false
	}
	hid.mu.Lock()
	defer hid.mu.Unlock()
	if !hid.have {
		return false
	}
	l := newHidLearner(control, time.Now())
	l.rest, l.restBtn = map[uint32]int32{}, map[uint32]bool{} // the rest position is whatever it is right now
	for k, v := range hid.snap.Val {
		l.rest[k] = v
	}
	for k, v := range hid.snap.Btn {
		l.restBtn[k] = v
	}
	hid.lrn = l
	return true
}

type HidInfo struct {
	Path string `json:"path"`
	Name string `json:"name"`
	VID  int    `json:"vid"`
	PID  int    `json:"pid"`
}

// dsKind says whether a USB vendor/product pair is a PlayStation pad MashInput
// understands without learning: 5 = DualSense / Edge, 4 = DualShock 4.
func dsKind(vid, pid int) int {
	if vid != 0x054C {
		return 0
	}
	switch pid {
	case 0x0CE6, 0x0DF2:
		return 5
	case 0x05C4, 0x09CC:
		return 4
	}
	return 0
}

// dsState reads the standard USB input report (ID 1) of a DualSense or DualShock 4.
func dsState(b []byte, kind int) State {
	var o State
	if len(b) < 10 || b[0] != 1 {
		return o
	}
	ax := func(v byte) float64 { return (float64(v) - 127.5) / 127.5 }
	o.LX, o.LY = ax(b[1]), -ax(b[2]) // the pad reports up as small numbers, XInput as large
	o.RX, o.RY = ax(b[3]), -ax(b[4])
	face, shoulder, sys := b[8], b[9], byte(0)
	if kind == 5 {
		o.LT, o.RT = float64(b[5])/255, float64(b[6])/255
		if len(b) > 10 {
			sys = b[10]
		}
	} else {
		face, shoulder = b[5], b[6]
		o.LT, o.RT = float64(b[8])/255, float64(b[9])/255
		sys = b[7]
	}
	switch face & 0x0F { // D-pad hat, 8 = released
	case 0:
		o.Buttons |= btnUp
	case 1:
		o.Buttons |= btnUp | btnRght
	case 2:
		o.Buttons |= btnRght
	case 3:
		o.Buttons |= btnRght | btnDown
	case 4:
		o.Buttons |= btnDown
	case 5:
		o.Buttons |= btnDown | btnLeft
	case 6:
		o.Buttons |= btnLeft
	case 7:
		o.Buttons |= btnLeft | btnUp
	}
	set := func(on bool, name string) {
		if on {
			o.Buttons |= buttonBits[name]
		}
	}
	set(face&0x10 != 0, "x") // square
	set(face&0x20 != 0, "a") // cross
	set(face&0x40 != 0, "b") // circle
	set(face&0x80 != 0, "y") // triangle
	set(shoulder&0x01 != 0, "lb")
	set(shoulder&0x02 != 0, "rb")
	set(shoulder&0x10 != 0, "back")  // Create / Share
	set(shoulder&0x20 != 0, "start") // Options
	set(shoulder&0x40 != 0, "ls")
	set(shoulder&0x80 != 0, "rs")
	if sys&0x01 != 0 {
		o.Buttons |= 0x0400 // PS button = guide
	}
	return o
}
