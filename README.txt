MASHINPUT - live controller tuning for Windows

SETUP (once)
1. Install Go 1.22 or newer: https://go.dev/dl/
2. Install ViGEmBus: https://github.com/nefarius/ViGEmBus/releases
3. Optional but recommended: HidHide, so the game only sees the virtual pad.
   Add MashInput.exe under Applications, tick your real pad under Devices, enable hiding, replug the pad.
4. Turn off Steam Input for Rocket League and close DS4Windows or similar tools.
5. Double-click build.bat in this folder. It makes MashInput.exe.

USE
Plug in your pad BEFORE starting MashInput. A GameSir must be in XInput mode (green light; hold View+Menu for 2 seconds to cycle modes).
Run MashInput.exe and a window opens. Both chips at the bottom of the sidebar should turn green.
Closing the window leaves it running; run the exe again to reopen. Press Quit to stop.
Settings are saved in %APPDATA%\MashInput\config.json.

MENUS
Deadzones     stick view with Steam-style readouts, Circle / Cross / Square, deadzone source (Off, Standard 8%, Custom),
              two-handle size slider, advanced yaw and pitch deadzones, smooth or jump ramp, anti-deadzone, corner reach,
              zoom, copy to other stick, reset stick
Stick tweaks  straight-line snap, yaw and pitch sensitivity, snapback filter, invert, calibrate center, center offsets
Triggers      start and end points per trigger
Curves        linear, relaxed, extra relaxed, aggressive, extra aggressive, wide, custom
Bindings      button remap
Speed         polling rate up to 8000 Hz, input delay, snappiness check, which controller slot is read
Profiles      saved profiles, export and import, controller shortcuts (hold Back + D-pad to load a profile,
              Back + right stick click toggles bypass)

COMPARING WITH STEAM INPUT
Turn Steam Input off for the game, then set the same shape and the same two deadzone numbers in both.
Hold the stick still and compare "Physical joystick position" and "Translated output value".
For Square at deadzone 10 and max output 88, a stick at 69% (about 35 degrees up-left) reads 90% in both.

NOTES
- Online Rocket League uses Easy Anti-Cheat. Virtual controllers are at your own risk.
- Only XInput pads for now. No PlayStation support yet.
- go test runs the maths tests (they also run on non-Windows computers).

UPDATING
Quit MashInput, unzip the new files over this folder, then run build.bat again.

UPDATES
Download MashInput.exe from the Releases page on GitHub (github.com/mashimonster/MashInput/releases).
Builds from there show "MashInput vX is available - Update now" in the app when a newer release exists.
Builds made locally with build.bat are "dev" builds and never offer updates.
To publish a new version (maintainer): release.bat v1.0.1
Keep the exe in the same folder/path, so HidHide exceptions keep working.

EXTRA BUTTONS (paddles etc.)
XInput mode only reports the standard Xbox buttons. For the extra GameSir buttons:
1. Put the pad in DInput mode (see the pad's manual / GameSir Connect).
2. Open the Controller menu, choose "Raw HID (DInput mode)", pick the pad.
3. Press Learn next to each control and press or move it. "Learn all missing" walks through the standard ones.
4. Bindings then lists L4, R4 and Extra 1-6 as buttons you can map.
Hide the real pad from games with HidHide (allow MashInput.exe), or the game sees two pads.
