//go:build windows

package session

import (
	"syscall"
	"unsafe"
)

// IsProcessElevated checks if current process has elevated Administrator privileges on Windows.
func IsProcessElevated() bool {
	// First check: shell32.dll -> IsUserAnAdmin
	shell32 := syscall.NewLazyDLL("shell32.dll")
	if shell32.Load() == nil {
		proc := shell32.NewProc("IsUserAnAdmin")
		if proc.Find() == nil {
			ret, _, _ := proc.Call()
			if ret != 0 {
				return true
			}
		}
	}

	// Secondary check: advapi32.dll -> OpenProcessToken + GetTokenInformation (TokenElevation = 20)
	advapi32 := syscall.NewLazyDLL("advapi32.dll")
	if advapi32.Load() == nil {
		openProcessToken := advapi32.NewProc("OpenProcessToken")
		getTokenInformation := advapi32.NewProc("GetTokenInformation")
		if openProcessToken.Find() == nil && getTokenInformation.Find() == nil {
			var token syscall.Handle
			currentProcess, _ := syscall.GetCurrentProcess()
			// TOKEN_QUERY = 0x0008
			r1, _, _ := openProcessToken.Call(uintptr(currentProcess), uintptr(0x0008), uintptr(unsafe.Pointer(&token)))
			if r1 != 0 {
				defer syscall.CloseHandle(token)
				var elevation uint32
				var size uint32
				r2, _, _ := getTokenInformation.Call(uintptr(token), uintptr(20), uintptr(unsafe.Pointer(&elevation)), uintptr(4), uintptr(unsafe.Pointer(&size)))
				if r2 != 0 && elevation != 0 {
					return true
				}
			}
		}
	}

	return false
}
