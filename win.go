//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// ownSlot is the XInput slot of our own virtual pad, or -1 while unknown.
var ownSlot atomic.Int32

func init() { ownSlot.Store(-1) }

type guid struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

var vigemGUID = guid{0x96E42B22, 0xF5E9, 0x42F8, [8]byte{0xB0, 0x43, 0xED, 0x0F, 0x93, 0x2F, 0x01, 0x4F}}

type ifaceData struct {
	Size     uint32
	Class    guid
	Flags    uint32
	Reserved uintptr
}

var (
	setupapi   = syscall.NewLazyDLL("setupapi.dll")
	pClassDevs = setupapi.NewProc("SetupDiGetClassDevsW")
	pEnumIface = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	pDetail    = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	pDestroy   = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
	winmm      = syscall.NewLazyDLL("winmm.dll")
	pTimer     = winmm.NewProc("timeBeginPeriod")
)

func platformStart() { pTimer.Call(1) }

// showError pops up a message box (the program has no console window).
func showError(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

// openBrowser shows the page in its own app-style window (no tabs) using Edge
// or Chrome, and falls back to the default browser.
func openBrowser(url string) {
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		for _, rel := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
			p := filepath.Join(base, rel)
			if _, err := os.Stat(p); err == nil {
				if exec.Command(p, "--app="+url, "--window-size=1250,900").Start() == nil {
					return
				}
			}
		}
	}
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// devicePath returns the first present device exposing the interface.
func devicePath(g *guid) (string, error) {
	set, _, err := pClassDevs.Call(uintptr(unsafe.Pointer(g)), 0, 0, 0x02|0x10)
	if set == ^uintptr(0) {
		return "", fmt.Errorf("device list unavailable: %w", err)
	}
	defer pDestroy.Call(set)
	var d ifaceData
	d.Size = uint32(unsafe.Sizeof(d))
	if r, _, _ := pEnumIface.Call(set, 0, uintptr(unsafe.Pointer(g)), 0, uintptr(unsafe.Pointer(&d))); r == 0 {
		return "", nil
	}
	var need uint32
	pDetail.Call(set, uintptr(unsafe.Pointer(&d)), 0, 0, uintptr(unsafe.Pointer(&need)), 0)
	if need < 8 {
		return "", errors.New("device path unavailable")
	}
	buf := make([]uint32, (need+3)/4)
	buf[0] = 6
	if unsafe.Sizeof(uintptr(0)) == 8 {
		buf[0] = 8
	}
	if r, _, _ := pDetail.Call(set, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(need), 0, 0); r == 0 {
		return "", errors.New("device path unavailable")
	}
	w := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[1])), (need-4)/2)
	return syscall.UTF16ToString(w), nil
}

// ---- ViGEmBus virtual Xbox 360 pad ----

func ctl(fn, access uint32) uint32 { return 0x2A<<16 | access<<14 | fn<<2 }

var (
	ioPlugin  = ctl(0x801, 2)
	ioUnplug  = ctl(0x802, 2)
	ioVersion = ctl(0x803, 2)
	ioReady   = ctl(0x804, 2)
	ioSubmit  = ctl(0x801+0x201, 2)
	ioSubDS4  = ctl(0x801+0x202, 2)
	ioIndex   = ctl(0x801+0x206, 3)
)

func words(v ...uint32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], x)
	}
	return b
}

func ioctl(h syscall.Handle, code uint32, in, out []byte) error {
	var n uint32
	var op *byte
	if len(out) > 0 {
		op = &out[0]
	}
	return syscall.DeviceIoControl(h, code, &in[0], uint32(len(in)), op, uint32(len(out)), &n, nil)
}

type vigemPad struct {
	bus    syscall.Handle
	serial uint32
	ps     bool // appears as a DualShock 4 instead of an Xbox 360 pad
}

func newOutput(kind string) (*vigemPad, error) {
	ps := kind == "ps"
	path, err := devicePath(&vigemGUID)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("ViGEmBus driver not found. Install it, then restart Symput")
	}
	p16, _ := syscall.UTF16PtrFromString(path)
	bus, err := syscall.CreateFile(p16, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open ViGEmBus: %w", err)
	}
	if err := ioctl(bus, ioVersion, words(8, 1), nil); err != nil {
		syscall.CloseHandle(bus)
		return nil, fmt.Errorf("ViGEmBus version not compatible: %w", err)
	}
	for serial := uint32(1); serial <= 16; serial++ {
		req := words(16, serial, 0, 0)
		binary.LittleEndian.PutUint16(req[12:], 0x045E) // Xbox 360 vendor
		binary.LittleEndian.PutUint16(req[14:], 0x028E) // Xbox 360 product
		if ps {
			binary.LittleEndian.PutUint32(req[8:], 2)       // target type: DualShock 4 (wired)
			binary.LittleEndian.PutUint16(req[12:], 0x054C) // Sony
			binary.LittleEndian.PutUint16(req[14:], 0x05C4) // DualShock 4
		}
		if ioctl(bus, ioPlugin, req, nil) != nil {
			continue
		}
		_ = ioctl(bus, ioReady, words(8, serial), nil)
		p := &vigemPad{bus, serial, ps}
		return p, nil
	}
	syscall.CloseHandle(bus)
	return nil, errors.New("could not create the virtual controller")
}

func axis16(v float64) uint16 {
	v = clampF(v, -1, 1) * 32767
	return uint16(int16(math_round(v)))
}

func math_round(v float64) float64 {
	if v >= 0 {
		return float64(int64(v + 0.5))
	}
	return float64(int64(v - 0.5))
}

func (p *vigemPad) Send(s State) error {
	if p.ps {
		buf := make([]byte, 20)
		binary.LittleEndian.PutUint32(buf[0:], 20)
		binary.LittleEndian.PutUint32(buf[4:], p.serial)
		r := ds4Report(s)
		copy(buf[8:], r[:])
		return ioctl(p.bus, ioSubDS4, buf, nil)
	}
	b := make([]byte, 20)
	le := binary.LittleEndian
	le.PutUint32(b[0:], 20)
	le.PutUint32(b[4:], p.serial)
	le.PutUint16(b[8:], s.Buttons)
	b[10] = byte(clampF(s.LT, 0, 1)*255 + 0.5)
	b[11] = byte(clampF(s.RT, 0, 1)*255 + 0.5)
	le.PutUint16(b[12:], axis16(s.LX))
	le.PutUint16(b[14:], axis16(s.LY))
	le.PutUint16(b[16:], axis16(s.RX))
	le.PutUint16(b[18:], axis16(s.RY))
	return ioctl(p.bus, ioSubmit, b, nil)
}

func (p *vigemPad) Close() {
	ownSlot.Store(-1)
	_ = ioctl(p.bus, ioUnplug, words(8, p.serial), nil)
	syscall.CloseHandle(p.bus)
}

// ---- XInput reading ----

type xinputState struct {
	Packet  uint32
	Buttons uint16
	LT, RT  byte
	LX, LY  int16
	RX, RY  int16
}

func findXInput() *syscall.LazyProc {
	for _, n := range []string{"xinput1_4.dll", "xinput1_3.dll", "xinput9_1_0.dll"} {
		p := syscall.NewLazyDLL(n).NewProc("XInputGetState")
		if p.Find() == nil {
			return p
		}
	}
	return nil
}

func readPad(p *syscall.LazyProc, slot int) (State, uint32, bool) {
	var x xinputState
	if r, _, _ := p.Call(uintptr(slot), uintptr(unsafe.Pointer(&x))); r != 0 {
		return State{}, 0, false
	}
	return State{
		LX: float64(x.LX) / 32768, LY: float64(x.LY) / 32768,
		RX: float64(x.RX) / 32768, RY: float64(x.RY) / 32768,
		LT: float64(x.LT) / 255, RT: float64(x.RT) / 255, Buttons: x.Buttons,
	}, x.Packet, true
}

func hideConsole(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// closeAppWindows asks the Symput window (titled "Symput") to close, so Quit really closes it.
func closeAppWindows() {
	u32 := syscall.NewLazyDLL("user32.dll")
	enum, getTitle, post := u32.NewProc("EnumWindows"), u32.NewProc("GetWindowTextW"), u32.NewProc("PostMessageW")
	cb := syscall.NewCallback(func(h uintptr, _ uintptr) uintptr {
		var b [64]uint16
		n, _, _ := getTitle.Call(h, uintptr(unsafe.Pointer(&b[0])), 64)
		if n > 0 && syscall.UTF16ToString(b[:n]) == "Symput" {
			post.Call(h, 0x0010, 0, 0) // WM_CLOSE
		}
		return 1
	})
	enum.Call(cb, 0)
}

// keepAppIcon gives the Symput window our own icon, loaded from the exe's
// resources at exact sizes. The browser otherwise builds the taskbar icon from
// the page favicon, which comes out blurry.
func keepAppIcon() {
	u32 := syscall.NewLazyDLL("user32.dll")
	k32 := syscall.NewLazyDLL("kernel32.dll")
	enum, getTitle, send := u32.NewProc("EnumWindows"), u32.NewProc("GetWindowTextW"), u32.NewProc("SendMessageW")
	loadImg, getMod := u32.NewProc("LoadImageW"), k32.NewProc("GetModuleHandleW")
	mod, _, _ := getMod.Call(0)
	load := func(sz uintptr) uintptr {
		h, _, _ := loadImg.Call(mod, 1, 1, sz, sz, 0) // resource id 1, IMAGE_ICON
		return h
	}
	big, small := load(64), load(32)
	if big == 0 || small == 0 {
		return
	}
	cb := syscall.NewCallback(func(h uintptr, _ uintptr) uintptr {
		var b [64]uint16
		n, _, _ := getTitle.Call(h, uintptr(unsafe.Pointer(&b[0])), 64)
		if n > 0 && syscall.UTF16ToString(b[:n]) == "Symput" {
			send.Call(h, 0x0080, 1, big)   // WM_SETICON, ICON_BIG
			send.Call(h, 0x0080, 0, small) // ICON_SMALL
		}
		return 1
	})
	for {
		enum.Call(cb, 0)
		time.Sleep(2 * time.Second)
	}
}
