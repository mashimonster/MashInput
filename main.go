package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

//go:embed icon256.png
var iconPNG []byte

//go:embed ui/index.html
var page []byte

// addr is where the settings page is served. 17420 is tried first; if Windows or another
// program has that port, the next ones are used.
var addr = "127.0.0.1:17420"

type SlotInfo struct {
	Present bool    `json:"present"`
	Own     bool    `json:"own"`
	Active  bool    `json:"active"`
	LX      float64 `json:"lx"`
	LY      float64 `json:"ly"`
}

type Live struct {
	Slots     [4]SlotInfo `json:"slots"`
	Raw       State       `json:"raw"`
	Out       State       `json:"out"`
	Connected bool        `json:"connected"`
	Slot      int         `json:"slot"`
	Virtual   bool        `json:"virtual"`
	Err       string      `json:"err"`
	LoopHz    int         `json:"loopHz"`
	PadHz     int         `json:"padHz"`
	Rev       int         `json:"rev"` // changes when settings change from the controller
}

type App struct {
	mu   sync.Mutex
	cfg  Config
	live Live
}

func cfgPath() string {
	d, _ := os.UserConfigDir()
	old := filepath.Join(d, "Tunepad", "config.json")
	d = filepath.Join(d, "MashInput")
	_ = os.MkdirAll(d, 0o755)
	p := filepath.Join(d, "config.json")
	if _, err := os.Stat(p); err != nil { // carry over settings from the Tunepad name
		if b, err := os.ReadFile(old); err == nil {
			_ = os.WriteFile(p, b, 0o644)
		}
	}
	return p
}

func load() Config {
	c := defaultConfig()
	if b, err := os.ReadFile(cfgPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	c.fix()
	return c
}

func save(c Config) {
	if b, err := json.MarshalIndent(c, "", " "); err == nil {
		_ = os.WriteFile(cfgPath(), b, 0o644)
	}
}

func (a *App) set(f func(l *Live)) { a.mu.Lock(); f(&a.live); a.mu.Unlock() }

func (a *App) snapshot() Config { a.mu.Lock(); defer a.mu.Unlock(); return a.cfg }

// loadProfile switches to a saved profile, keeping the profile list and shortcuts.
func (a *App) loadProfile(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.cfg.Profiles {
		if p.Name == name && name != "" {
			a.cfg.Settings = p.Settings
			a.live.Rev++
			save(a.cfg)
			return true
		}
	}
	return false
}

func (a *App) toggleBypass() {
	a.mu.Lock()
	a.cfg.Bypass = !a.cfg.Bypass
	a.live.Rev++
	save(a.cfg)
	a.mu.Unlock()
}

func (a *App) run() {
	platformStart()
	xi := findXInput()
	var pad *vigemPad
	padKind := "xbox"
	slot := -1
	var lastPkt uint32
	loops, pkts := 0, 0
	secAt := time.Now()
	scanAt := time.Time{}
	var lastPk [4]uint32
	next := time.Now()
	var lastSent State
	first := true
	var lastBtn uint16
	var stallUntil time.Time // while this is in the future the deadzones are raised
	var lastJump uint16
	var sbL, sbR snapback
	var dl delayLine
	for {
		a.mu.Lock()
		cfg := a.cfg
		a.mu.Unlock()

		want := cfg.Output
		if pad != nil && padKind != want { // the person switched Xbox / PlayStation
			pad.Close()
			pad = nil
			a.set(func(l *Live) { l.Virtual = false })
		}
		hidMode := cfg.Input.Mode == "hid"
		if !hidMode {
			hidClose()
		}
		if xi == nil && !hidMode {
			a.set(func(l *Live) { l.Err = "XInput is not available on this PC" })
			time.Sleep(time.Second)
			continue
		}
		var raw State
		var pkt uint32
		if hidMode {
			if !hidEnsure(cfg.Input.Device) {
				if pad != nil {
					pad.Close()
					pad = nil
					a.set(func(l *Live) { l.Virtual = false })
				}
				a.set(func(l *Live) {
					l.Connected, l.Slot = false, -1
					l.Err = "No HID game controller found. Put the pad in DInput mode and pick it in the Controller menu."
				})
				time.Sleep(250 * time.Millisecond)
				continue
			}
			if pad == nil {
				p, err := newOutput(want)
				a.set(func(l *Live) {
					l.Virtual = err == nil
					if err != nil {
						l.Err = err.Error()
					}
				})
				if err != nil {
					time.Sleep(time.Second)
					continue
				}
				pad = p
				padKind = want
				first = true
			}
			slot = -1
			if !hidWith(func(s *HidSnap) { raw = hidState(cfg.Input.Map, s) }) {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			pkt = hidSeq.Load()
		} else {
			own := int(ownSlot.Load())
			if time.Since(scanAt) >= 250*time.Millisecond {
				scanAt = time.Now()
				var sl [4]SlotInfo
				for i := 0; i < 4; i++ {
					st, pk, ok := readPad(xi, i)
					sl[i] = SlotInfo{Present: ok, Own: pad != nil && i == own, Active: ok && pk != lastPk[i], LX: st.LX, LY: st.LY}
					lastPk[i] = pk
				}
				a.set(func(l *Live) { l.Slots = sl })
			}
			// Make the virtual pad first, so that with the real pad unplugged it takes
			// the first XInput slot (player 1). Its slot is the one that newly appears,
			// and it is never destroyed just because the real pad goes away.
			if pad == nil {
				var before [4]bool
				for i := 0; i < 4; i++ {
					_, _, before[i] = readPad(xi, i)
				}
				p, err := newOutput(want)
				a.set(func(l *Live) {
					l.Virtual = err == nil
					if err != nil {
						l.Err = err.Error()
					}
				})
				if err != nil {
					time.Sleep(time.Second)
					continue
				}
				pad = p
				padKind = want
				first = true
				slot = -1
				found := -1
				for n := 0; n < 100 && found < 0 && want == "xbox"; n++ {
					time.Sleep(50 * time.Millisecond)
					for i := 0; i < 4; i++ {
						if _, _, ok := readPad(xi, i); ok && !before[i] {
							found = i
							break
						}
					}
				}
				if want == "ps" { // a DualShock 4 does not use an XInput slot
					ownSlot.Store(-1)
					own = -1
				} else if found < 0 { // cannot tell which pad is ours, so start again
					pad.Close()
					pad = nil
					continue
				} else {
					ownSlot.Store(int32(found))
					own = found
				}
			}
			src := cfg.Source
			if src == own {
				src = -1
			}
			if src >= 0 && slot >= 0 && slot != src {
				slot = -1 // the person picked another source
			}
			if slot < 0 {
				for i := 0; i < 4; i++ {
					if i == own || (src >= 0 && i != src) {
						continue
					}
					if _, _, ok := readPad(xi, i); ok {
						slot = i
						break
					}
				}
				if slot < 0 {
					a.set(func(l *Live) { l.Connected = false; l.Slot = -1 })
					time.Sleep(250 * time.Millisecond)
					continue
				}
			}
			var ok bool
			raw, pkt, ok = readPad(xi, slot)
			if !ok {
				pad.Send(State{}) // the virtual pad stays, so let go of everything
				lastSent, first = State{}, true
				slot = -1
				a.set(func(l *Live) { l.Connected = false })
				continue
			}
		}
		if pkt != lastPkt {
			pkts++
			lastPkt = pkt
		}
		now := time.Now()
		if cfg.Shortcuts.Enabled { // Back plus a direction loads a profile, Back plus right stick click toggles bypass
			pressed := raw.Buttons &^ lastBtn
			lastBtn = raw.Buttons
			if raw.Buttons&btnBack != 0 {
				name := ""
				switch {
				case pressed&btnUp != 0:
					name = cfg.Shortcuts.Up
				case pressed&btnRght != 0:
					name = cfg.Shortcuts.Right
				case pressed&btnDown != 0:
					name = cfg.Shortcuts.Down
				case pressed&btnLeft != 0:
					name = cfg.Shortcuts.Left
				}
				if name != "" && a.loadProfile(name) {
					cfg = a.snapshot()
					dl.reset()
				}
				if pressed&btnRS != 0 {
					a.toggleBypass()
					cfg = a.snapshot()
				}
				raw.Buttons &^= btnUp | btnDown | btnLeft | btnRght | btnRS // the game never sees the second button
			}
		} else {
			lastBtn = raw.Buttons
		}
		if cfg.Stall.Enabled { // a jump press starts the short window with raised deadzones
			if bit := buttonBits[cfg.Stall.button()]; raw.Buttons&bit != 0 && lastJump&bit == 0 {
				stallUntil = now.Add(time.Duration(cfg.Stall.ms()) * time.Millisecond)
			}
			lastJump = raw.Buttons
		}
		var out State
		if cfg.Bypass {
			out = raw
		} else {
			pin := raw
			pin.LX, pin.LY = sbL.filter(now, raw.LX-cfg.Left.CenterX, raw.LY-cfg.Left.CenterY, cfg.Left.Snapback)
			pin.RX, pin.RY = sbR.filter(now, raw.RX-cfg.Right.CenterX, raw.RY-cfg.Right.CenterY, cfg.Right.Snapback)
			if cfg.Stall.Enabled && now.Before(stallUntil) {
				sc := cfg
				if cfg.Stall.Left {
					stallStick(&sc.Left, cfg.Stall.extra())
				}
				if cfg.Stall.Right {
					stallStick(&sc.Right, cfg.Stall.extra())
				}
				out = process(&sc, pin)
			} else {
				out = process(&cfg, pin)
			}
		}
		out = dl.apply(now, out, cfg.Delay)
		if first || out != lastSent { // an unchanged report needs no resend
			if err := pad.Send(out); err != nil {
				pad.Close()
				pad = nil
				continue
			}
			lastSent, first = out, false
		}
		loops++
		a.set(func(l *Live) { l.Raw, l.Out, l.Connected, l.Slot, l.Err = raw, out, true, slot, "" })
		if time.Since(secAt) >= time.Second {
			lh, ph := loops, pkts
			a.set(func(l *Live) { l.LoopHz, l.PadHz = lh, ph })
			loops, pkts, secAt = 0, 0, time.Now()
		}
		next = next.Add(time.Second / time.Duration(cfg.PollHz))
		if d := time.Until(next); d > 0 {
			if cfg.PollHz > 1000 { // sleeping is too coarse above 1000 Hz, so wait by spinning
				for time.Now().Before(next) {
					runtime.Gosched()
				}
			} else {
				time.Sleep(d)
			}
		} else if d < -50*time.Millisecond {
			next = time.Now()
		}
	}
}

// alreadyRunning reports whether a Symput answers on this address.
func alreadyRunning(a string) bool {
	c := http.Client{Timeout: 800 * time.Millisecond}
	r, err := c.Get("http://" + a + "/api/live")
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == 200
}

// crash records an unexpected failure where it can be found and shows it, because the
// program has no console window and would otherwise just vanish.
func crash(what string, v any) {
	msg := fmt.Sprintf("%s: %v\n\n%s", what, v, debug.Stack())
	if d, err := os.UserConfigDir(); err == nil {
		d = filepath.Join(d, "MashInput")
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "crash.log"), []byte(msg), 0o644)
	}
	showError("Symput stopped", fmt.Sprintf("%s: %v\n\nDetails were saved to %%APPDATA%%\\MashInput\\crash.log", what, v))
}

// logPanic writes a recovered panic to crash.log without stopping the program.
func logPanic(what string, v any) {
	msg := fmt.Sprintf("%s: %v\n\n%s", what, v, debug.Stack())
	if d, err := os.UserConfigDir(); err == nil {
		d = filepath.Join(d, "MashInput")
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "crash.log"), []byte(msg), 0o644)
	}
}

// guard is deferred at the top of a helper goroutine so that one failing pad cannot take the
// whole program down.
func guard(what string) {
	if r := recover(); r != nil {
		logPanic(what, r)
	}
}

func safeGo(what string, f func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				crash(what, r)
				os.Exit(1)
			}
		}()
		f()
	}()
}

func main() {
	defer func() {
		if r := recover(); r != nil {
			crash("startup", r)
			os.Exit(1)
		}
	}()
	restarted := len(os.Args) > 1 && os.Args[1] == "--restarted"
	var ln net.Listener
	var err error
	for i := 0; i < 30 && ln == nil; i++ {
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		if !restarted {
			break
		}
		time.Sleep(200 * time.Millisecond) // the previous copy is still closing
	}
	if ln == nil {
		if alreadyRunning(addr) { // already running: just open the window again
			openBrowser("http://" + addr)
			return
		}
		// Something else (or a Windows reserved range) holds the port: use another one.
		for p := 17421; p <= 17440 && ln == nil; p++ {
			if alreadyRunning(fmt.Sprintf("127.0.0.1:%d", p)) {
				openBrowser(fmt.Sprintf("http://127.0.0.1:%d", p))
				return
			}
			if l, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); e == nil {
				ln = l
			}
		}
		if ln == nil {
			if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				showError("Symput can't start", "No local port could be opened: "+err.Error())
				return
			}
		}
		addr = ln.Addr().String()
	}
	a := &App{cfg: load()}
	a.live.Slot = -1
	safeGo("controller loop", a.run)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("/api/live", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		l := a.live
		a.mu.Unlock()
		json.NewEncoder(w).Encode(l)
	})
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if r.Header.Get("X-MashInput") != "1" { // blocks other websites from changing settings
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			c := defaultConfig()
			if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&c) != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			a.mu.Lock()
			c.Input.Map = a.cfg.Input.Map // learned controls only change through the learn buttons
			c.fix()
			a.cfg = c
			a.mu.Unlock()
			save(c)
		}
		a.mu.Lock()
		c := a.cfg
		a.mu.Unlock()
		json.NewEncoder(w).Encode(c)
	})
	mux.HandleFunc("/api/reconnect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-MashInput") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		msg, err := reconnectPads()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Write([]byte(msg))
	})
	mux.HandleFunc("/icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(iconPNG)
	})
	mux.HandleFunc("/api/hh", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(hhInfo())
	})
	hhAct := func(f func(string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.Header.Get("X-MashInput") != "1" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if err := f(r.URL.Query().Get("id")); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
			}
		}
	}
	mux.HandleFunc("/api/hh/hide", hhAct(hhHide))
	mux.HandleFunc("/api/hh/unhide", hhAct(hhUnhide))
	hid.onDone = func(control string, src HidSrc) {
		a.mu.Lock()
		if a.cfg.Input.Map == nil {
			a.cfg.Input.Map = map[string]HidSrc{}
		}
		a.cfg.Input.Map[control] = src
		a.live.Rev++
		save(a.cfg)
		a.mu.Unlock()
	}
	mux.HandleFunc("/api/hid/devices", func(w http.ResponseWriter, r *http.Request) {
		l := hidList()
		if l == nil {
			l = []HidInfo{}
		}
		json.NewEncoder(w).Encode(l)
	})
	mux.HandleFunc("/api/hid/status", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(hidStatus())
	})
	mux.HandleFunc("/api/hid/learn", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-MashInput") != "1" || !hidStartLearn(r.URL.Query().Get("c")) {
			http.Error(w, "cannot learn right now (is the pad open in HID mode?)", http.StatusBadRequest)
		}
	})
	mux.HandleFunc("/api/hid/clear", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-MashInput") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		a.mu.Lock()
		if c := r.URL.Query().Get("c"); c == "all" {
			a.cfg.Input.Map = map[string]HidSrc{}
		} else {
			delete(a.cfg.Input.Map, c)
		}
		a.live.Rev++
		save(a.cfg)
		a.mu.Unlock()
	})
	updateRoutes(mux)
	safeGo("updater", updateLoop)
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("X-MashInput") == "1" {
			go func() { closeAppWindows(); time.Sleep(250 * time.Millisecond); os.Exit(0) }()
		}
	})
	openBrowser("http://" + addr)
	if err := http.Serve(ln, mux); err != nil {
		showError("Symput stopped", err.Error())
	}
}
