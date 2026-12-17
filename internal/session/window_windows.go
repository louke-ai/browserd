//go:build windows

package session

import (
	"syscall"
	"time"
	"unsafe"
)

const swShowNormal = 1

// ensureBrowserWindowVisible forces Chromium's top-level browser window to appear when
// launched in headed mode from a parent process whose STARTUPINFO inherited SW_HIDE.
func ensureBrowserWindowVisible(pid int) {
	if pid <= 0 {
		return
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	enumWindows := user32.NewProc("EnumWindows")
	getWindowThreadProcessId := user32.NewProc("GetWindowThreadProcessId")
	getClassNameW := user32.NewProc("GetClassNameW")
	getWindowTextLengthW := user32.NewProc("GetWindowTextLengthW")
	getWindow := user32.NewProc("GetWindow")
	showWindow := user32.NewProc("ShowWindow")
	setForegroundWindow := user32.NewProc("SetForegroundWindow")

	const gwOwner = 4

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		shown := false
		cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			var procID uint32
			getWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&procID)))
			if int(procID) != pid {
				return 1
			}
			owner, _, _ := getWindow.Call(hwnd, gwOwner)
			if owner != 0 {
				return 1
			}
			titleLen, _, _ := getWindowTextLengthW.Call(hwnd)
			if titleLen == 0 {
				return 1
			}
			var classBuf [64]uint16
			n, _, _ := getClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
			if n == 0 {
				return 1
			}
			if syscall.UTF16ToString(classBuf[:n]) == "Chrome_WidgetWin_1" {
				showWindow.Call(hwnd, swShowNormal)
				setForegroundWindow.Call(hwnd)
				shown = true
			}
			return 1
		})
		enumWindows.Call(cb, 0)
		if shown {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}
