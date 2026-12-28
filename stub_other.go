//go:build !windows

package main

import (
	"errors"
	"log"
	"os/exec"
	"sync/atomic"
)

// Stand-ins so the tests can run on other systems. MashInput itself is Windows only.
var ownSlot atomic.Int32

type vigemPad struct{}
type xiProc struct{}

func showError(title, text string)               { log.Println(title+":", text) }
func closeAppWindows()                           {}
func platformStart()                             { _ = ownSlot.Load() }
func openBrowser(string)                         {}
func findXInput() *xiProc                        { return nil }
func newOutput(string) (*vigemPad, error)        { return nil, errors.New("Windows only") }
func readPad(*xiProc, int) (State, uint32, bool) { return State{}, 0, false }
func (p *vigemPad) Send(State) error             { return nil }
func (p *vigemPad) Close()                       {}

func hideConsole(*exec.Cmd) {}

func hidList() []HidInfo    { return nil }
func hidEnsure(string) bool { return false }
func hidClose()             {}

var rawChanges uint32
var rawDump string

func keepAppIcon() {}
