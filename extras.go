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
