package main

import (
	"math"
	"time"
)

// snapback hides the small bounce to the opposite side that a stick can make
// when it is released and springs back through the centre.
type snapback struct {
	at     time.Time
	dx, dy float64
}

const (
	snapbackArm    = 0.6  // how far the stick must have been pushed
	snapbackLimit  = 0.35 // largest bounce that is hidden
	snapbackWindow = 90 * time.Millisecond
)

func (s *snapback) filter(now time.Time, x, y float64, on bool) (float64, float64) {
	if !on {
		return x, y
	}
	m := math.Hypot(x, y)
	if m >= snapbackArm {
		s.at, s.dx, s.dy = now, x/m, y/m
		return x, y
	}
	if m > 0 && m < snapbackLimit && now.Sub(s.at) <= snapbackWindow && (x*s.dx+y*s.dy)/m < -0.5 {
		return 0, 0
	}
	return x, y
}

type sample struct {
	at time.Time
	s  State
}

const ringSize = 2048 // 256 ms of history even at 8000 Hz

// delayLine keeps recent samples so each input group can be read back late.
type delayLine struct {
	buf   [ringSize]sample
	head  int
	count int
}

func (d *delayLine) at(now time.Time, ms int) State {
	if ms <= 0 {
		return d.buf[d.head].s
	}
	cut := now.Add(-time.Duration(ms) * time.Millisecond)
	for i := 0; i < d.count; i++ {
		e := &d.buf[(d.head-i+ringSize)%ringSize]
		if !e.at.After(cut) {
			return e.s
		}
	}
	return State{} // not enough history yet, so nothing is ever sent early
}

// apply stores the newest sample and returns the state with each group delayed.
func (d *delayLine) apply(now time.Time, s State, c Delay) State {
	d.head = (d.head + 1) % ringSize
	d.buf[d.head] = sample{now, s}
	if d.count < ringSize {
		d.count++
	}
	if c.Left == 0 && c.Right == 0 && c.Buttons == 0 && c.Triggers == 0 {
		return s
	}
	l, r, b, t := d.at(now, c.Left), d.at(now, c.Right), d.at(now, c.Buttons), d.at(now, c.Triggers)
	return State{LX: l.LX, LY: l.LY, RX: r.RX, RY: r.RY, LT: t.LT, RT: t.RT, Buttons: b.Buttons}
}

func (d *delayLine) reset() { d.count = 0 }
