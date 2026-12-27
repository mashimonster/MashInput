//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	hidDLL         = syscall.NewLazyDLL("hid.dll")
	pHidGuid       = hidDLL.NewProc("HidD_GetHidGuid")
	pHidAttr       = hidDLL.NewProc("HidD_GetAttributes")
	pHidProduct    = hidDLL.NewProc("HidD_GetProductString")
	pHidPre        = hidDLL.NewProc("HidD_GetPreparsedData")
	pHidFreePre    = hidDLL.NewProc("HidD_FreePreparsedData")
	pHidCaps       = hidDLL.NewProc("HidP_GetCaps")
	pHidBtnCaps    = hidDLL.NewProc("HidP_GetButtonCaps")
	pHidValCaps    = hidDLL.NewProc("HidP_GetValueCaps")
	pHidUsages     = hidDLL.NewProc("HidP_GetUsages")
	pHidMaxUsages  = hidDLL.NewProc("HidP_MaxUsageListLength")
	pHidUsageValue = hidDLL.NewProc("HidP_GetUsageValue")
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	pCancelIoEx    = kernel32.NewProc("CancelIoEx")
	pHidGetInput   = hidDLL.NewProc("HidD_GetInputReport")
)

const hidpInput = 0
const hidpOK = 0x00110000

type hidpCaps struct {
	Usage, UsagePage                                         uint16
	InputLen, OutputLen, FeatureLen                          uint16
	Reserved                                                 [17]uint16
	LinkNodes, InBtn, InVal, InData, OutBtn, OutVal, OutData uint16
	FeatBtn, FeatVal, FeatData                               uint16
}

type valCap struct {
	page, usage, link uint16
	lo, hi            int32
	bits              uint16
}

type hidDev struct {
	h        syscall.Handle
	pre      uintptr
	repLen   int
	btnPages []uint16
	maxBtn   map[uint16]uint32
	vals     []valCap
	repIDs   []byte
	ds       int
	stop     bool
}

var cur *hidDev

func hidDevicePaths() []string {
	var g guid
	pHidGuid.Call(uintptr(unsafe.Pointer(&g)))
	set, _, _ := pClassDevs.Call(uintptr(unsafe.Pointer(&g)), 0, 0, 0x12) // present devices, interfaces
	if set == 0 || set == ^uintptr(0) {
		return nil
	}
	defer pDestroy.Call(set)
	var out []string
	for i := 0; ; i++ {
		var d ifaceData
		d.Size = uint32(unsafe.Sizeof(d))
		if r, _, _ := pEnumIface.Call(set, 0, uintptr(unsafe.Pointer(&g)), uintptr(i), uintptr(unsafe.Pointer(&d))); r == 0 {
			break
		}
		var need uint32
		pDetail.Call(set, uintptr(unsafe.Pointer(&d)), 0, 0, uintptr(unsafe.Pointer(&need)), 0)
		if need < 8 || need > 2048 {
			continue
		}
		buf := make([]byte, need)
		binary.LittleEndian.PutUint32(buf, 8) // cbSize of SP_DEVICE_INTERFACE_DETAIL_DATA_W on 64-bit
		if r, _, _ := pDetail.Call(set, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(need), 0, 0); r == 0 {
			continue
		}
		u := make([]uint16, 0, need/2)
		for j := 4; j+1 < len(buf); j += 2 {
			c := binary.LittleEndian.Uint16(buf[j:])
			if c == 0 {
				break
			}
			u = append(u, c)
		}
		out = append(out, string(utf16.Decode(u)))
	}
	return out
}

func openHandle(path string, write bool) (syscall.Handle, error) {
	p, _ := syscall.UTF16PtrFromString(path)
	acc := uint32(syscall.GENERIC_READ)
	if write {
		acc |= syscall.GENERIC_WRITE
	}
	return syscall.CreateFile(p, acc, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
}

type devInfo struct {
	HidInfo
	page, usage uint16
}

// describe asks a HID device what it is. Some devices (Steam's or an anti-cheat's) never
// answer, and a stuck call here used to freeze the whole program, so each device is asked
// in the background with a time limit, and the answer is remembered.
var (
	descMu    sync.Mutex
	descCache = map[string]descEntry{}
)

type descEntry struct {
	di   devInfo
	ok   bool
	when time.Time
}

func describe(path string) (devInfo, bool) {
	descMu.Lock()
	e, have := descCache[path]
	descMu.Unlock()
	if have && (e.ok || time.Since(e.when) < 5*time.Second) {
		return e.di, e.ok
	}
	type res struct {
		di devInfo
		ok bool
	}
	ch := make(chan res, 1)
	go func() {
		defer guard("asking a device what it is")
		di, ok := describeNow(path)
		ch <- res{di, ok}
	}()
	var r res
	select {
	case r = <-ch:
	case <-time.After(700 * time.Millisecond):
	}
	descMu.Lock()
	descCache[path] = descEntry{r.di, r.ok, time.Now()}
	descMu.Unlock()
	return r.di, r.ok
}

func describeNow(path string) (devInfo, bool) {
	h, err := openHandle(path, false)
	if err != nil {
		return devInfo{}, false
	}
	defer syscall.CloseHandle(h)
	var attr struct {
		Size         uint32
		VID, PID, Ve uint16
	}
	attr.Size = uint32(unsafe.Sizeof(attr))
	if r, _, _ := pHidAttr.Call(uintptr(h), uintptr(unsafe.Pointer(&attr))); r == 0 {
		return devInfo{}, false
	}
	var name [128]uint16
	pHidProduct.Call(uintptr(h), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2))
	di := devInfo{HidInfo: HidInfo{Path: path, Name: syscall.UTF16ToString(name[:]), VID: int(attr.VID), PID: int(attr.PID)}}
	var pre uintptr
	if r, _, _ := pHidPre.Call(uintptr(h), uintptr(unsafe.Pointer(&pre))); r != 0 {
		var c hidpCaps
		if st, _, _ := pHidCaps.Call(pre, uintptr(unsafe.Pointer(&c))); st == hidpOK {
			di.page, di.usage = c.UsagePage, c.Usage
		}
		pHidFreePre.Call(pre)
	}
	if di.Name == "" {
		di.Name = "HID device"
	}
	return di, true
}

// hidList lists game controllers and joysticks.
func hidList() []HidInfo {
	var out []HidInfo
	for _, p := range hidDevicePaths() {
		if d, ok := describe(p); ok && d.page == 1 && (d.usage == 4 || d.usage == 5) {
			if strings.Contains(strings.ToLower(d.Name), "virtual") {
				continue
			}
			out = append(out, d.HidInfo)
		}
	}
	return out
}

func pickDevice(want string) string {
	l := hidList()
	for _, d := range l {
		if d.Path == want && want != "" {
			return d.Path
		}
	}
	for _, d := range l { // PlayStation pads first: their layout is built in
		if dsKind(d.VID, d.PID) != 0 {
			return d.Path
		}
	}
	for _, d := range l { // then GameSir
		if d.VID == 0x3537 {
			return d.Path
		}
	}
	if len(l) > 0 {
		return l[0].Path
	}
	return ""
}

func (d *hidDev) close() {
	d.stop = true
	pCancelIoEx.Call(uintptr(d.h), 0)
	syscall.CloseHandle(d.h)
	if d.pre != 0 {
		pHidFreePre.Call(d.pre)
	}
}

func openDev(path string) *hidDev {
	h, err := openHandle(path, true)
	if err != nil {
		if h, err = openHandle(path, false); err != nil {
			return nil
		}
	}
	d := &hidDev{h: h, maxBtn: map[uint16]uint32{}}
	if r, _, _ := pHidPre.Call(uintptr(h), uintptr(unsafe.Pointer(&d.pre))); r == 0 {
		syscall.CloseHandle(h)
		return nil
	}
	var c hidpCaps
	if st, _, _ := pHidCaps.Call(d.pre, uintptr(unsafe.Pointer(&c))); st != hidpOK || c.InputLen == 0 {
		d.close()
		return nil
	}
	d.repLen = int(c.InputLen)
	if n := int(c.InBtn); n > 0 {
		raw := make([]byte, 72*n)
		cnt := uint16(n)
		if st, _, _ := pHidBtnCaps.Call(hidpInput, uintptr(unsafe.Pointer(&raw[0])), uintptr(unsafe.Pointer(&cnt)), d.pre); st == hidpOK {
			seen := map[uint16]bool{}
			for i := 0; i < int(cnt); i++ {
				pg := binary.LittleEndian.Uint16(raw[i*72:])
				d.repIDs = append(d.repIDs, raw[i*72+2])
				if !seen[pg] {
					seen[pg] = true
					d.btnPages = append(d.btnPages, pg)
					m, _, _ := pHidMaxUsages.Call(hidpInput, uintptr(pg), d.pre)
					d.maxBtn[pg] = uint32(m)
				}
			}
		}
	}
	if n := int(c.InVal); n > 0 {
		raw := make([]byte, 72*n)
		cnt := uint16(n)
		if st, _, _ := pHidValCaps.Call(hidpInput, uintptr(unsafe.Pointer(&raw[0])), uintptr(unsafe.Pointer(&cnt)), d.pre); st == hidpOK {
			for i := 0; i < int(cnt); i++ {
				b := raw[i*72 : (i+1)*72]
				d.repIDs = append(d.repIDs, b[2])
				v := valCap{page: binary.LittleEndian.Uint16(b[0:]), link: binary.LittleEndian.Uint16(b[6:]), bits: binary.LittleEndian.Uint16(b[18:]),
					lo: int32(binary.LittleEndian.Uint32(b[40:])), hi: int32(binary.LittleEndian.Uint32(b[44:]))}
				if b[12] != 0 { // a range of usages
					a, z := binary.LittleEndian.Uint16(b[56:]), binary.LittleEndian.Uint16(b[58:])
					for u := a; u <= z && z-a < 64; u++ {
						v.usage = u
						d.vals = append(d.vals, v)
					}
				} else {
					v.usage = binary.LittleEndian.Uint16(b[56:])
					d.vals = append(d.vals, v)
				}
			}
		}
	}
	return d
}

func (d *hidDev) parse(rep []byte, s *HidSnap) {
	for _, pg := range d.btnPages {
		n := d.maxBtn[pg]
		if n == 0 {
			continue
		}
		list := make([]uint16, n)
		cnt := uint32(n)
		st, _, _ := pHidUsages.Call(hidpInput, uintptr(pg), 0, uintptr(unsafe.Pointer(&list[0])), uintptr(unsafe.Pointer(&cnt)), d.pre, uintptr(unsafe.Pointer(&rep[0])), uintptr(len(rep)))
		if st != hidpOK {
			continue // another report ID
		}
		for k := range s.Btn {
			if uint16(k>>16) == pg {
				s.Btn[k] = false
			}
		}
		for _, u := range list[:cnt] {
			s.Btn[hkey(pg, u)] = true
		}
	}
	for _, v := range d.vals {
		var raw uint32
		st, _, _ := pHidUsageValue.Call(hidpInput, uintptr(v.page), uintptr(v.link), uintptr(v.usage), uintptr(unsafe.Pointer(&raw)), d.pre, uintptr(unsafe.Pointer(&rep[0])), uintptr(len(rep)))
		if st != hidpOK {
			continue
		}
		val := int32(raw)
		if v.lo < 0 && v.bits > 0 && v.bits < 32 {
			val = int32(raw<<(32-v.bits)) >> (32 - v.bits)
		}
		k := hkey(v.page, v.usage)
		s.Val[k] = val
		s.Rng[k] = [2]int32{v.lo, v.hi}
	}
}

func (d *hidDev) run(path, name string) {
	buf := make([]byte, d.repLen)
	snap := HidSnap{Btn: map[uint32]bool{}, Val: map[uint32]int32{}, Rng: map[uint32][2]int32{}}
	// Many pads only send a report when something changes, so ask for the current one now.
	// The pad counts as open from here on, even before the first button press.
	hid.mu.Lock()
	hid.have, hid.name, hid.path = true, name, path
	hid.snap = HidSnap{Btn: map[uint32]bool{}, Val: map[uint32]int32{}, Rng: map[uint32][2]int32{}}
	hid.mu.Unlock()
	hid.mu.Lock()
	hid.info = fmt.Sprintf("report %d bytes, %d button groups, %d value controls", d.repLen, len(d.btnPages), len(d.vals))
	hid.mu.Unlock()
	// Ask the pad for its current state, but never wait for it: some pads never answer this request.
	go func() {
		defer guard("first pad report")
		for _, id := range append([]byte{0}, d.repIDs...) {
			first := make([]byte, d.repLen)
			first[0] = id
			if r, _, _ := pHidGetInput.Call(uintptr(d.h), uintptr(unsafe.Pointer(&first[0])), uintptr(len(first))); r != 0 {
				hid.mu.Lock()
				if hidSeq.Load() == 0 && !d.stop { // only if no real report arrived yet
					var s HidSnap = HidSnap{Btn: map[uint32]bool{}, Val: map[uint32]int32{}, Rng: map[uint32][2]int32{}}
					d.parse(first, &s)
					hid.snap = s
				}
				hid.mu.Unlock()
				return
			}
		}
	}()
	var prev []byte
	for !d.stop {
		var n uint32
		if err := syscall.ReadFile(d.h, buf, &n, nil); err != nil || n == 0 {
			hid.mu.Lock()
			hid.lastErr = "stopped reading the pad"
			if err != nil {
				hid.lastErr += ": " + err.Error()
			}
			hid.mu.Unlock()
			break
		}
		rawSeq.Add(1)
		hid.mu.Lock()
		if string(buf[:n]) != string(prev) {
			rawChanges++
			prev = append(prev[:0], buf[:n]...)
		}
		rawDump = fmt.Sprintf("% X", buf[:n])
		d.parse(buf[:n], &snap)
		// Also offer every 16-bit word of the raw report as an axis, so sticks can be
		// found by what actually moves even if the descriptor parsing misses them.
		for i := 0; i+1 < int(n); i++ {
			k := hkey(0xFF00, uint16(i))
			snap.Val[k] = int32(binary.LittleEndian.Uint16(buf[i:]))
			snap.Rng[k] = [2]int32{0, 65535}
		}
		hid.snap = HidSnap{Btn: cloneB(snap.Btn), Val: cloneV(snap.Val), Rng: snap.Rng}
		if d.ds != 0 {
			hid.snap.DS, hid.snap.Raw = d.ds, append([]byte(nil), buf[:n]...)
		}
		hid.have, hid.name, hid.path = true, name, path
		hid.mu.Unlock()
		hidPublish()
	}
	hid.mu.Lock()
	if hid.path == path {
		hid.have = false
	}
	hid.mu.Unlock()
	d.stop = true
}

func cloneB(m map[uint32]bool) map[uint32]bool {
	o := make(map[uint32]bool, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

func cloneV(m map[uint32]int32) map[uint32]int32 {
	o := make(map[uint32]int32, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

var rawChanges uint32
var rawDump string

var lastTry, hidFirst time.Time
var curPath string

// hidEnsure makes sure the chosen pad is open and being read. It returns true once reports flow.
func hidEnsure(device string) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			logPanic("opening the pad", r)
			cur, ok = nil, false
		}
	}()
	if cur != nil && cur.stop {
		cur.close()
		cur = nil
	}
	if cur != nil && device != "" && curPath != device {
		cur.close()
		cur = nil
	}
	if cur == nil {
		if time.Since(lastTry) < time.Second {
			return false
		}
		lastTry = time.Now()
		if hidFirst.IsZero() {
			hidFirst = time.Now()
		}
		// The Windows joystick API is only a fallback for pads the raw reader cannot open. It
		// is not started while a raw reader works, nor in the first seconds, because on some
		// PCs a joystick driver crashes the whole program when it is asked about its devices.
		fallback := func() bool {
			if time.Since(hidFirst) > 4*time.Second {
				winmmWanted.Store(true)
				winmmStart()
			}
			return hidHave()
		}
		p := pickDevice(device)
		if p == "" {
			return fallback()
		}
		d := openDev(p)
		if d == nil {
			return fallback()
		}
		winmmWanted.Store(false)
		di, _ := describe(p)
		d.ds = dsKind(di.VID, di.PID)
		cur, curPath = d, p
		go func() {
			defer guard("reading the pad")
			defer func() { d.stop = true }()
			d.run(p, di.Name)
		}()
	}
	hid.mu.Lock()
	ok = hid.have
	hid.mu.Unlock()
	return ok
}

func hidHave() bool {
	hid.mu.Lock()
	defer hid.mu.Unlock()
	return hid.have
}

func hidClose() {
	winmmWanted.Store(false)
	if cur != nil {
		cur.close()
		cur = nil
	}
	hid.mu.Lock()
	hid.have = false
	hid.mu.Unlock()
}
