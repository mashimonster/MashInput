//go:build windows

package main

import (
	"fmt"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Fallback reader: the old Windows joystick API (winmm). It reads DInput pads
// without any HID decoding. It is only used while the raw HID reader has
// received nothing, so the two never fight over the same snapshot.

var (
	winmmDLL     = syscall.NewLazyDLL("winmm.dll")
	pJoyPosEx    = winmmDLL.NewProc("joyGetPosEx")
	pJoyCapsW    = winmmDLL.NewProc("joyGetDevCapsW")
	pJoyNumDevs  = winmmDLL.NewProc("joyGetNumDevs")
	winmmRunning atomic.Bool
	rawSeq       atomic.Uint32 // reports received by the raw HID reader
)

type joyInfoEx struct {
	Size, Flags                                  uint32
	X, Y, Z, R, U, V, Buttons, ButtonNumber, POV uint32
	Res1, Res2                                   uint32
}

type joyCaps struct {
	Mid, Pid uint16
	Name     [32]uint16
	Rest     [(728 - 68) / 4]uint32
}

var joyAxes = []struct {
	key uint32
	get func(*joyInfoEx) uint32
}{
	{hkey(1, 0x30), func(j *joyInfoEx) uint32 { return j.X }},
	{hkey(1, 0x31), func(j *joyInfoEx) uint32 { return j.Y }},
	{hkey(1, 0x32), func(j *joyInfoEx) uint32 { return j.Z }},
	{hkey(1, 0x35), func(j *joyInfoEx) uint32 { return j.R }},
	{hkey(1, 0x33), func(j *joyInfoEx) uint32 { return j.U }},
	{hkey(1, 0x34), func(j *joyInfoEx) uint32 { return j.V }},
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// pickJoy chooses a connected pad. A GameSir wins; Microsoft/Xbox-style pads
// (vendor 045E) are skipped because MashInput's own virtual pad shows up as one.
// The second result lists every joystick Windows reports, for the status line.
func pickJoy() (int, string, string) {
	n, _, _ := pJoyNumDevs.Call()
	best, bestName, bestScore := -1, "", -1
	seen := ""
	for id := 0; id < int(n) && id < 16; id++ {
		var ji joyInfoEx
		ji.Size, ji.Flags = uint32(unsafe.Sizeof(ji)), 0xFF
		if r, _, _ := pJoyPosEx.Call(uintptr(id), uintptr(unsafe.Pointer(&ji))); r != 0 {
			continue
		}
		var c joyCaps
		pJoyCapsW.Call(uintptr(id), uintptr(unsafe.Pointer(&c)), unsafe.Sizeof(c))
		name := syscall.UTF16ToString(c.Name[:])
		seen += fmt.Sprintf(" [#%d %04x:%04x]", id, c.Mid, c.Pid)
		score := 2
		switch {
		case c.Mid == 0x3537:
			score = 3
		case c.Mid == 0x045E:
			continue
		}
		if score > bestScore {
			best, bestName, bestScore = id, name, score
		}
	}
	return best, bestName, seen
}

func winmmStart() {
	if !winmmRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer winmmRunning.Store(false)
		defer guard("joystick API")
		id, name := -1, ""
		snap := HidSnap{Btn: map[uint32]bool{}, Val: map[uint32]int32{}, Rng: map[uint32][2]int32{}}
		var lastPick time.Time
		var pickedSeen string
		for {
			if !winmmWanted.Load() {
				return
			}
			if rawSeq.Load() > 0 { // the raw reader works, leave it alone
				time.Sleep(500 * time.Millisecond)
				continue
			}
			if id < 0 {
				if time.Since(lastPick) < time.Second {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				lastPick = time.Now()
				var seen string
				id, name, seen = pickJoy()
				if id < 0 {
					hid.mu.Lock()
					hid.have = false
					hid.info = "Windows joystick API sees:" + seen + " - no pad that is not an Xbox-style device (Symput's own virtual pad is one)"
					hid.mu.Unlock()
					time.Sleep(100 * time.Millisecond)
					continue
				}
				pickedSeen = seen
			}
			var ji joyInfoEx
			ji.Size, ji.Flags = uint32(unsafe.Sizeof(ji)), 0xFF
			if r, _, _ := pJoyPosEx.Call(uintptr(id), uintptr(unsafe.Pointer(&ji))); r != 0 {
				id = -1
				hid.mu.Lock()
				hid.have = false
				hid.mu.Unlock()
				time.Sleep(200 * time.Millisecond)
				continue
			}
			for _, a := range joyAxes {
				snap.Val[a.key] = int32(a.get(&ji))
				snap.Rng[a.key] = [2]int32{0, 65535}
			}
			for b := 0; b < 32; b++ {
				snap.Btn[hkey(9, uint16(b+1))] = ji.Buttons&(1<<uint(b)) != 0
			}
			pov := int32(8) // centred
			if ji.POV != 0xFFFF && ji.POV != 0xFFFFFFFF && ji.POV < 36000 {
				pov = int32((ji.POV+2250)/4500) % 8
			}
			snap.Val[hatKey], snap.Rng[hatKey] = pov, [2]int32{0, 7}
			hid.mu.Lock()
			hid.snap = HidSnap{Btn: cloneB(snap.Btn), Val: cloneV(snap.Val), Rng: cloneR(snap.Rng)}
			hid.have, hid.name, hid.path = true, name+" (Windows joystick API)", "winmm"
			hid.info = "no raw HID reports, using the Windows joystick API; joysticks:" + pickedSeen
			hid.mu.Unlock()
			hidPublish()
			time.Sleep(time.Millisecond)
		}
	}()
}

func cloneR(m map[uint32][2]int32) map[uint32][2]int32 {
	o := make(map[uint32][2]int32, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

var winmmWanted atomic.Bool
