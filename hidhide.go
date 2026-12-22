package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// HidHide (by Nefarius, the same people as ViGEm) can hide the real pad from
// games so they only see MashInput's virtual one. This drives its command line tool.

type HHDevice struct {
	ID     string   `json:"id"` // the first instance path, used to pick it
	Name   string   `json:"name"`
	Paths  []string `json:"paths"`
	Hidden bool     `json:"hidden"`
	Guess  bool     `json:"guess"` // looks like a GameSir
}

type HHInfo struct {
	Installed bool       `json:"installed"`
	Devices   []HHDevice `json:"devices"`
	Cloak     bool       `json:"cloak"`
	Err       string     `json:"err"`
}

func hhCLI() string {
	for _, env := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		for _, rel := range []string{`Nefarius Software Solutions\HidHide\HidHideCLI.exe`, `Nefarius Software Solutions\HidHide\x64\HidHideCLI.exe`} {
			p := filepath.Join(base, rel)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func hhRun(cli string, args ...string) (string, error) {
	cmd := exec.Command(cli, args...)
	hideConsole(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		s := strings.TrimSpace(out.String())
		if err != nil {
			return s, errors.New(strings.TrimSpace(errb.String() + " " + s))
		}
		return s, nil
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		return "", errors.New("HidHide did not answer. Close the HidHide Configuration Client and try again.")
	}
}

// parseGaming reads the JSON that --dev-gaming prints.
func parseGaming(js string) []HHDevice {
	var cs []struct {
		Name    string `json:"friendlyName"`
		Devices []struct {
			Dev  string `json:"deviceInstancePath"`
			Base string `json:"baseContainerDeviceInstancePath"`
			Xusb string `json:"xusbDeviceInstancePath"`
			Here bool   `json:"present"`
		} `json:"devices"`
	}
	if json.Unmarshal([]byte(js), &cs) != nil {
		return nil
	}
	var out []HHDevice
	for _, c := range cs {
		d := HHDevice{Name: c.Name}
		seen := map[string]bool{}
		present := false
		add := func(p string) {
			if p != "" && !seen[strings.ToLower(p)] {
				seen[strings.ToLower(p)] = true
				d.Paths = append(d.Paths, p)
			}
		}
		for _, x := range c.Devices {
			present = present || x.Here
			add(x.Dev)
			add(x.Base)
			add(x.Xusb)
		}
		if len(d.Paths) == 0 || !present {
			continue
		}
		d.ID = d.Paths[0]
		low := strings.ToLower(d.Name + strings.Join(d.Paths, " "))
		d.Guess = strings.Contains(low, "gamesir") || strings.Contains(low, "vid_3537") || strings.Contains(low, "vid_054c")
		if d.Name == "" {
			d.Name = "Game controller"
		}
		out = append(out, d)
	}
	return out
}

func hhInfo() HHInfo {
	cli := hhCLI()
	if cli == "" {
		return HHInfo{Devices: []HHDevice{}}
	}
	info := HHInfo{Installed: true, Devices: []HHDevice{}}
	js, err := hhRun(cli, "--dev-gaming")
	if err != nil {
		info.Err = err.Error()
		return info
	}
	info.Devices = append(info.Devices, parseGaming(js)...)
	hidden, _ := hhRun(cli, "--dev-list")
	hl := strings.ToLower(hidden)
	for i := range info.Devices {
		all := true
		for _, p := range info.Devices[i].Paths {
			if !strings.Contains(hl, strings.ToLower(p)) {
				all = false
			}
		}
		info.Devices[i].Hidden = all
	}
	st, _ := hhRun(cli, "--cloak-state")
	info.Cloak = strings.Contains(strings.ToLower(st), "true") || strings.Contains(strings.ToLower(st), "on")
	return info
}

func hhFind(id string) (string, *HHDevice, error) {
	cli := hhCLI()
	if cli == "" {
		return "", nil, errors.New("HidHide is not installed")
	}
	js, err := hhRun(cli, "--dev-gaming")
	if err != nil {
		return "", nil, err
	}
	for _, d := range parseGaming(js) {
		if strings.EqualFold(d.ID, id) {
			dd := d
			return cli, &dd, nil
		}
	}
	return "", nil, errors.New("controller not found, press Refresh")
}

// hhHide lets MashInput see the pad, hides it from everything else and turns hiding on.
func hhHide(id string) error {
	cli, d, err := hhFind(id)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := hhRun(cli, "--app-reg", exe); err != nil {
		return err
	}
	paths := append([]string{}, d.Paths...)
	paths = append(paths, hhExtraPaths(d.Paths)...)
	for _, p := range paths {
		if _, err := hhRun(cli, "--dev-hide", p); err != nil {
			return err
		}
	}
	_, err = hhRun(cli, "--cloak-on")
	return err
}

func hhUnhide(id string) error {
	cli, d, err := hhFind(id)
	if err != nil {
		return err
	}
	paths := append([]string{}, d.Paths...)
	paths = append(paths, hhExtraPaths(d.Paths)...)
	for _, p := range paths {
		if _, err := hhRun(cli, "--dev-unhide", p); err != nil {
			return err
		}
	}
	return nil
}

// hhExtraPaths finds the USB child devices of the pad (the XInput part,
// "...&MI_00\...", and "...&IG_xx\..." nodes) that HidHide's own list leaves
// out. Games read XInput through these, so they have to be hidden too.
func hhExtraPaths(have []string) []string {
	seen := map[string]bool{}
	for _, p := range have {
		seen[strings.ToUpper(p)] = true
	}
	var out []string
	done := map[string]bool{}
	for _, p := range have {
		u := strings.ToUpper(p)
		if !strings.HasPrefix(u, `USB\VID_`) {
			continue
		}
		parts := strings.Split(u, `\`)
		if len(parts) < 2 || done[parts[1]] {
			continue
		}
		done[parts[1]] = true
		pat := `USB\` + parts[1] + `&*`
		cmd := exec.Command("powershell", "-NoProfile", "-Command",
			"Get-PnpDevice -PresentOnly | Where-Object { $_.InstanceId -like '"+pat+"' } | ForEach-Object { $_.InstanceId }")
		hideConsole(cmd)
		b, err := cmd.Output()
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if l == "" || seen[strings.ToUpper(l)] {
				continue
			}
			seen[strings.ToUpper(l)] = true
			out = append(out, l)
		}
	}
	return out
}
