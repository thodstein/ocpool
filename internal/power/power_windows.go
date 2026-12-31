//go:build windows

// Package power принимает Windows WM_POWERBROADCAST (пробуждение из сна)
// через скрытое message-only окно.
package power

import (
	"context"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmPowerBroadcast      = 0x0218
	pbtApmResumeAutomatic = 0x0012
	pbtApmResumeSuspend   = 0x0007
	hwndMessage           = ^uintptr(2) // (HWND)-3
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

var (
	callbackMu  sync.Mutex
	resumeCb    func()
	windowReady = make(chan struct{}, 1)
)

var wndProcCallback = syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
	if uint32(message) == wmPowerBroadcast {
		if wParam == pbtApmResumeAutomatic || wParam == pbtApmResumeSuspend {
			callbackMu.Lock()
			cb := resumeCb
			callbackMu.Unlock()
			if cb != nil {
				go cb()
			}
		}
		return 1
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
})

// Start создаёт скрытое message-only окно и слушает WM_POWERBROADCAST.
// Возвращает канал, закрывающийся после инициализации окна. Работает до
// отмены ctx (затем уничтожает окно и выходит из цикла сообщений).
func Start(ctx context.Context, onResume func()) (<-chan struct{}, error) {
	callbackMu.Lock()
	resumeCb = onResume
	callbackMu.Unlock()

	className, _ := syscall.UTF16PtrFromString("OCPoolPowerMessageWindow")
	hInstance, _, _ := procGetModuleHandleW.Call(0)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProcCallback,
		hInstance:     hInstance,
		lpszClassName: className,
	}
	// Регистрация класса может вернуть ошибку «уже зарегистрирован» — игнорируем.
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0,
		hwndMessage, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return nil, err
	}

	ready := make(chan struct{})
	close(ready)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var m msg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	go func() {
		<-ctx.Done()
		_, _, _ = procPostQuitMessage.Call(0)
		_, _, _ = procDestroyWindow.Call(hwnd)
	}()

	return ready, nil
}

var _ = windows.Handle(0)
