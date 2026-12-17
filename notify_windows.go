package main

import (
	"errors"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// On Windows the notification is a balloon on the switcher's own tray icon,
// which Windows 10 and 11 show as a toast under the exe's name. That needs
// no Start menu shortcut or app ID, unlike a toast of its own.

var procShellNotifyIcon = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")

const (
	nimModify = 0x1
	nifInfo   = 0x10
	// niifInfo shows the info icon; niifRespectQuietTime holds the toast
	// back during the first hour after a new user signs in and in Focus.
	niifInfo             = 0x1
	niifRespectQuietTime = 0x80
	// trayIconID is the uID fyne.io/systray gives its icon.
	trayIconID = 100
	// trayClass is the window class fyne.io/systray registers.
	trayClass = "SystrayClass"
)

// notifyIconData is NOTIFYICONDATAW, as fyne.io/systray passes it.
type notifyIconData struct {
	Size            uint32
	Wnd             windows.HWND
	ID, Flags       uint32
	CallbackMessage uint32
	Icon            windows.Handle
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	TimeoutVersion  uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        windows.GUID
	BalloonIcon     windows.Handle
}

func showNotification(app, title, body string) error {
	wnd := trayWindow()
	if wnd == 0 {
		return errors.New("tray icon window not found")
	}
	nid := notifyIconData{Wnd: wnd, ID: trayIconID, Flags: nifInfo, InfoFlags: niifInfo | niifRespectQuietTime}
	nid.Size = uint32(unsafe.Sizeof(nid))
	copyUTF16(nid.InfoTitle[:], title)
	copyUTF16(nid.Info[:], body)
	if r, _, err := procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&nid))); r == 0 {
		return err
	}
	return nil
}

// trayWindow finds the window of this process that owns the tray icon, once:
// it lives as long as the tray, and Go allows only so many callbacks. Other
// programs built on fyne.io/systray use the same class name. Notifications
// start after the tray is up, so the window is there by then.
var trayWindow = sync.OnceValue(func() windows.HWND {
	pid := uint32(os.Getpid())
	var found windows.HWND
	cb := syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var owner uint32
		if _, err := windows.GetWindowThreadProcessId(h, &owner); err != nil || owner != pid {
			return 1
		}
		buf := make([]uint16, 64)
		if n, err := windows.GetClassName(h, &buf[0], int32(len(buf))); err == nil && windows.UTF16ToString(buf[:n]) == trayClass {
			found = h
			return 0
		}
		return 1
	})
	// EnumWindows reports an error when the callback stops it early.
	_ = windows.EnumWindows(cb, nil)
	return found
})

// copyUTF16 copies s into dst, cut to fit with room for the final zero.
func copyUTF16(dst []uint16, s string) {
	u := windows.StringToUTF16(s)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}
