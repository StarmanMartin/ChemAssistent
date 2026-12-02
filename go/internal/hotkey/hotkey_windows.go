//go:build windows

package hotkey

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmHotkey = 0x0312
	wmQuit   = 0x0012
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	procRegister     = user32.NewProc("RegisterHotKey")
	procUnregister   = user32.NewProc("UnregisterHotKey")
	procGetMessage   = user32.NewProc("GetMessageW")
	procPostThreadMs = user32.NewProc("PostThreadMessageW")
)

type point struct{ x, y int32 }
type msg struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      point
}

// Listen registers modifiers+key (ModControl... | virtual key, see
// ParseAccelerator/VirtualKey) with RegisterHotKey and calls callback, in the
// listener's goroutine, on every press. The hotkey belongs to the thread that
// registers it, which then runs the message loop. stop ends the loop and
// unregisters. An error means the registration failed (used by another program?).
func Listen(modifiers, key int, callback func()) (stop func(), err error) {
	type started struct {
		thread uint32
		err    error
	}
	ready := make(chan started, 1)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		thread := windows.GetCurrentThreadId()
		r, _, callErr := procRegister.Call(0, 1, uintptr(modifiers|ModNoRepeat), uintptr(key))
		if r == 0 {
			ready <- started{err: errors.New("could not register the hotkey (is it used by another program?): " + callErr.Error())}
			return
		}
		ready <- started{thread: thread}
		var m msg
		for {
			r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			if m.message == wmHotkey {
				callback()
			}
		}
		procUnregister.Call(0, 1)
	}()
	s := <-ready
	if s.err != nil {
		return nil, s.err
	}
	return func() {
		procPostThreadMs.Call(uintptr(s.thread), wmQuit, 0, 0)
		<-done
	}, nil
}
