package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// reconnectScript restarts the USB devices of real Xbox-style pads. Run after Symput has
// created its virtual pad, Windows hands the real pad the next free player number, so the
// virtual pad stays player 1. It needs administrator rights, hence the permission prompt.
const reconnectScript = `
$ids = @{}
Get-PnpDevice -PresentOnly | ForEach-Object {
  if ($_.Class -eq 'XnaComposite' -or $_.FriendlyName -like '*xbox*') {
    $t = $_.InstanceId
    if ($t -like 'USB\VID_*&MI_*' -or $t -like 'USB\VID_*&IG_*') {
      $t = (Get-PnpDeviceProperty -InstanceId $t -KeyName 'DEVPKEY_Device_Parent' -ErrorAction SilentlyContinue).Data
    }
    if ($t -and $t -like 'USB\VID_*') {
      $p = (Get-PnpDeviceProperty -InstanceId $t -KeyName 'DEVPKEY_Device_Parent' -ErrorAction SilentlyContinue).Data
      if (-not ($p -like 'ROOT\*')) { $ids[$t] = 1 }
    }
  }
}
$log = @()
foreach ($i in $ids.Keys) { $log += ($i + ' : ' + ((& pnputil /restart-device "$i" 2>&1) -join ' ')) }
if ($ids.Count -eq 0) { $log += 'no pad found' }
$log | Out-File -Encoding utf8 -FilePath "@@RESULT@@"
`

// reconnectPads asks Windows for permission, then restarts the real pads. It returns a short
// summary for the page.
func reconnectPads() (string, error) {
	dir := os.TempDir()
	script := filepath.Join(dir, "symput-reconnect.ps1")
	result := filepath.Join(dir, "symput-reconnect.txt")
	os.Remove(result)
	if err := os.WriteFile(script, []byte(strings.ReplaceAll(reconnectScript, "@@RESULT@@", result)), 0o600); err != nil {
		return "", err
	}
	defer os.Remove(script)
	cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command",
		"Start-Process powershell -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '-NoProfile','-ExecutionPolicy','Bypass','-File','\""+script+"\"'")
	hideConsole(cmd)
	if err := cmd.Run(); err != nil {
		return "", errors.New("Windows did not give permission (or PowerShell is missing)")
	}
	time.Sleep(300 * time.Millisecond)
	b, err := os.ReadFile(result)
	if err != nil {
		return "", errors.New("the restart did not report back, so it probably did not run")
	}
	defer os.Remove(result)
	txt := strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", ""))
	txt = strings.TrimPrefix(txt, "\ufeff")
	if strings.Contains(txt, "no pad found") {
		return "No Xbox-style pad was found to reconnect.", nil
	}
	return "Reconnected: " + txt, nil
}
