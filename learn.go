package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Learning watches the raw sticks and keeps small running statistics (never a
// recording of your play): where each stick rests, how far you really push,
// how far off a straight line your "straight" pushes are, and how often the
// stick bounces back after release. Suggestions come from those numbers, and
// "Apply live" can use them on the fly.

type LearnCfg struct {
	Record bool `json:"record"` // collect statistics
	Assist bool `json:"assist"` // use the learned values live
}

type stickStats struct {
	RestN    int         `json:"restN"`
	RestX    float64     `json:"restX"`
	RestY    float64     `json:"restY"`
	Peaks    []float64   `json:"peaks"`  // strongest push of each of the last 400 pushes
	Angles   [20]float64 `json:"angles"` // off-axis angle of near-straight pushes, 1 degree bins
	Releases int         `json:"releases"`
	Bounces  int         `json:"bounces"`

	// working state, not saved
	lastX, lastY float64
	moveAt       time.Time
	pushing      bool
	peak         float64
	dx, dy       float64
	relAt        time.Time
	bounceMax    float64
	inWindow     bool
}

const (
	restMag      = 0.15
	restStill    = 150 * time.Millisecond
	pushStart    = 0.3
	peakMin      = 0.5
	straightMag  = 0.6
	straightRat  = 0.35
	bounceWindow = 90 * time.Millisecond
	bounceMin    = 0.2
	minRest      = 200
	minAngles    = 400
	minReleases  = 20
)

func (s *stickStats) feed(now time.Time, x, y float64) {
	m := math.Hypot(x, y)
	if math.Abs(x-s.lastX)+math.Abs(y-s.lastY) > 0.004 {
		s.moveAt = now
	}
	s.lastX, s.lastY = x, y
	if m < restMag && now.Sub(s.moveAt) > restStill {
		s.RestN++
		r := math.Max(1/float64(s.RestN), 0.002) // slow average, adapts over time
		s.RestX += (x - s.RestX) * r
		s.RestY += (y - s.RestY) * r
	}
	switch {
	case m > pushStart:
		if !s.pushing {
			s.pushing, s.peak, s.inWindow = true, 0, false
		}
		if m > s.peak {
			s.peak, s.dx, s.dy = m, x/m, y/m
		}
	case s.pushing && m < restMag:
		s.pushing = false
		if s.peak >= peakMin {
			if len(s.Peaks) >= 400 {
				s.Peaks = s.Peaks[1:]
			}
			s.Peaks = append(s.Peaks, s.peak)
			s.Releases++
			s.relAt, s.bounceMax, s.inWindow = now, 0, true
		}
	}
	if s.inWindow {
		if opp := -(x*s.dx + y*s.dy); opp > s.bounceMax {
			s.bounceMax = opp
		}
		if now.Sub(s.relAt) > bounceWindow {
			s.inWindow = false
			if s.bounceMax > bounceMin {
				s.Bounces++
			}
		}
	}
	if m > straightMag {
		ax, ay := math.Abs(x), math.Abs(y)
		hi, lo := math.Max(ax, ay), math.Min(ax, ay)
		if hi > 0 && lo/hi < straightRat {
			b := int(math.Atan(lo/hi) * 180 / math.Pi)
			if b > 19 {
				b = 19
			}
			s.Angles[b]++
			var tot float64
			for _, v := range s.Angles {
				tot += v
			}
			if tot > 200000 { // keep it adaptive
				for i := range s.Angles {
					s.Angles[i] /= 2
				}
			}
		}
	}
}

type Suggest struct {
	Ready      bool    `json:"ready"`
	CenterX    float64 `json:"cx"` // percent
	CenterY    float64 `json:"cy"` // percent
	HaveCenter bool    `json:"haveCenter"`
	Reach      float64 `json:"reach"` // percent, 95th percentile of your strongest pushes
	HaveReach  bool    `json:"haveReach"`
	Snap       float64 `json:"snap"` // degrees
	HaveSnap   bool    `json:"haveSnap"`
	BounceRate float64 `json:"bounce"` // 0..1
	HaveBounce bool    `json:"haveBounce"`
	Snapback   bool    `json:"snapback"`
	RestN      int     `json:"restN"`
	Pushes     int     `json:"pushes"`
}

func (s *stickStats) suggest() Suggest {
	var g Suggest
	g.RestN, g.Pushes = s.RestN, s.Releases
	if s.RestN >= minRest {
		g.HaveCenter = true
		g.CenterX = clampF(s.RestX, -0.3, 0.3) * 100
		g.CenterY = clampF(s.RestY, -0.3, 0.3) * 100
	}
	if len(s.Peaks) >= minReleases {
		p := append([]float64(nil), s.Peaks...)
		sort.Float64s(p)
		g.HaveReach = true
		g.Reach = math.Round(p[int(float64(len(p)-1)*0.95)] * 100)
	}
	var tot float64
	for _, v := range s.Angles {
		tot += v
	}
	if tot >= minAngles {
		var c float64
		for i, v := range s.Angles {
			c += v
			if c >= tot*0.8 {
				g.HaveSnap, g.Snap = true, float64(i+1)
				break
			}
		}
		g.Snap = clampF(g.Snap, 0, 20)
	}
	if s.Releases >= minReleases {
		g.HaveBounce = true
		g.BounceRate = float64(s.Bounces) / float64(s.Releases)
		g.Snapback = g.BounceRate > 0.25
	}
	g.Ready = g.HaveCenter || g.HaveReach || g.HaveSnap || g.HaveBounce
	return g
}

type Learner struct {
	mu          sync.Mutex
	Left, Right stickStats
	dirty       bool
	savedAt     time.Time
	cacheAt     time.Time
	cacheL      Suggest
	cacheR      Suggest
}

type learnFile struct {
	Left, Right stickStats
}

var learner Learner

func learnPath() string {
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "MashInput", "learn.json")
}

func (l *Learner) load() {
	b, err := os.ReadFile(learnPath())
	if err != nil {
		return
	}
	var f learnFile
	if json.Unmarshal(b, &f) == nil {
		l.mu.Lock()
		l.Left, l.Right = f.Left, f.Right
		l.mu.Unlock()
	}
}

func (l *Learner) save() {
	l.mu.Lock()
	b, _ := json.Marshal(learnFile{l.Left, l.Right})
	l.dirty = false
	l.mu.Unlock()
	p := learnPath()
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, b, 0o644)
}

// feed takes the raw sticks (before any correction).
func (l *Learner) feed(now time.Time, lx, ly, rx, ry float64) {
	l.mu.Lock()
	l.Left.feed(now, lx, ly)
	l.Right.feed(now, rx, ry)
	l.dirty = true
	due := now.Sub(l.savedAt) > 30*time.Second
	if due {
		l.savedAt = now
	}
	l.mu.Unlock()
	if due {
		l.save()
	}
}

func (l *Learner) suggestions() (Suggest, Suggest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Left.suggest(), l.Right.suggest()
}

// cached avoids re-sorting on every report when it is used in the fast loop.
func (l *Learner) cached(now time.Time) (Suggest, Suggest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.cacheAt) > 500*time.Millisecond {
		l.cacheAt = now
		l.cacheL, l.cacheR = l.Left.suggest(), l.Right.suggest()
	}
	return l.cacheL, l.cacheR
}

func (l *Learner) reset() {
	l.mu.Lock()
	l.Left, l.Right = stickStats{}, stickStats{}
	l.cacheAt = time.Time{}
	l.mu.Unlock()
	l.save()
}

// assist overlays the learned values on a copy of the settings.
func assistStick(s *Stick, g Suggest) {
	if g.HaveCenter {
		s.CenterX, s.CenterY = g.CenterX/100, g.CenterY/100
	}
	if g.HaveSnap && g.Snap > s.Snap {
		s.Snap = g.Snap
	}
	if g.HaveBounce && g.Snapback {
		s.Snapback = true
	}
}

// applySuggestions writes the learned values into the stick's own settings.
func applySuggestion(s *Stick, g Suggest) {
	if g.HaveCenter {
		s.CenterX, s.CenterY = g.CenterX/100, g.CenterY/100
	}
	if g.HaveReach && s.Source == "custom" {
		s.Outer = clampF(g.Reach, s.Inner+1, 100)
	}
	if g.HaveSnap {
		s.Snap = g.Snap
	}
	if g.HaveBounce {
		s.Snapback = g.Snapback
	}
	s.fix()
}
