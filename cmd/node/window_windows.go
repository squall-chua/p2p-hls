package main

import (
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// The app's own window around the UI: a plain Win32 window filled by WebView2, the
// Edge engine that Windows comes with.

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassEx          = user32.NewProc("RegisterClassExW")
	procCreateWindowEx           = user32.NewProc("CreateWindowExW")
	procDefWindowProc            = user32.NewProc("DefWindowProcW")
	procGetMessage               = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessage          = user32.NewProc("DispatchMessageW")
	procPostMessage              = user32.NewProc("PostMessageW")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetWindowLongPtr         = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtr         = user32.NewProc("SetWindowLongPtrW")
	procGetWindowPlacement       = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement       = user32.NewProc("SetWindowPlacement")
	procMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo           = user32.NewProc("GetMonitorInfoW")
	procGetDpiForSystem          = user32.NewProc("GetDpiForSystem")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procLoadCursor               = user32.NewProc("LoadCursorW")
	procDwmSetWindowAttribute    = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

const (
	wmMove        = 0x0003
	wmSize        = 0x0005
	wmSetFocus    = 0x0007
	wmClose       = 0x0010
	wmMoving      = 0x0216
	wmDPIChanged  = 0x02E0
	wmShowUI      = 0x8000 // WM_APP
	swHide        = 0
	swShow        = 5
	swRestore     = 9
	gwlStyle      = ^uintptr(15)    // GWL_STYLE, -16
	wsOverlapped  = 0x00CF0000      // WS_OVERLAPPEDWINDOW
	swpNoActivate = 0x0010 | 0x0004 // and SWP_NOZORDER
	swpFrame      = 0x0020 | 0x0200 // SWP_FRAMECHANGED | SWP_NOOWNERZORDER
	useDefaultPos = 0x80000000
)

type rect struct{ left, top, right, bottom int32 }

type wndClassEx struct {
	size, style                        uint32
	wndProc                            uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	iconSm                             uintptr
}

type windowPlacement struct {
	length, flags, showCmd uint32
	min, max               struct{ x, y int32 }
	normal                 rect
}

type monitorInfo struct {
	size          uint32
	monitor, work rect
	flags         uint32
}

// uiWindow is created the first time it is shown. Closing it quits the program;
// minimized, it leaves others watching from us.
type uiWindow struct {
	hwnd   uintptr
	view   *edge.Chromium
	url    string
	quit   func()
	open   bool            // the page is loaded
	before windowPlacement // full screen
	broken atomic.Bool
}

var (
	windowOnce sync.Once
	theWindow  *uiWindow // nil if there is no WebView2
)

// showWindow opens the UI in our own window, or brings it to the front. It reports
// false if this computer can't, in which case the browser has to do. quit is called
// when the User closes the window.
func showWindow(url, dataDir string, quit func()) bool {
	windowOnce.Do(func() {
		if version, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString(""); err != nil || version == "" {
			slog.Warn("WebView2 isn't installed; using the browser", "err", err)
			return
		}
		ready := make(chan *uiWindow)
		go runWindow(url, dataDir, quit, ready)
		theWindow = <-ready
	})
	if theWindow == nil || theWindow.broken.Load() {
		return false
	}
	_, _, _ = procPostMessage.Call(theWindow.hwnd, wmShowUI, 0, 0)
	return true
}

// letOthersTakeFocus lets the running program come to the front on our behalf:
// Windows only allows that to the one the User just started.
func letOthersTakeFocus() {
	_, _, _ = procAllowSetForegroundWindow.Call(^uintptr(0))
}

func runWindow(url, dataDir string, quit func(), ready chan<- *uiWindow) {
	runtime.LockOSThread() // a window's messages arrive on the thread that made it
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		slog.Warn("can't open a window; using the browser", "err", err)
		ready <- nil
		return
	}
	w := &uiWindow{url: url, quit: quit}
	failed := func(err error) {
		// The library ends the program after this returns. Our peers may be watching
		// something, so leave just this thread behind and use the browser instead.
		slog.Error("the window failed; using the browser", "err", err)
		w.broken.Store(true)
		_, _, _ = procShowWindow.Call(w.hwnd, swHide)
		_ = openBrowser(url)
		select {}
	}
	class, _ := windows.UTF16PtrFromString("P2PHLS")
	title, _ := windows.UTF16PtrFromString("P2P HLS")
	cursor, _, _ := procLoadCursor.Call(0, 32512) // IDC_ARROW
	wc := wndClassEx{
		wndProc: syscall.NewCallback(w.proc), className: class, cursor: cursor,
		icon: loadIcon(32), iconSm: loadIcon(16),
	}
	wc.size = uint32(unsafe.Sizeof(wc))
	_, _, _ = procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	dpi, _, _ := procGetDpiForSystem.Call()
	hwnd, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), wsOverlapped,
		useDefaultPos, useDefaultPos, 1280*dpi/96, 860*dpi/96, 0, 0, 0, 0)
	if hwnd == 0 {
		slog.Warn("can't open a window; using the browser", "err", err)
		ready <- nil
		return
	}
	w.hwnd = hwnd
	dark := int32(1)                                                                      // like the UI, unless the User switches it
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4) // DWMWA_USE_IMMERSIVE_DARK_MODE
	ready <- w

	view := edge.NewChromium()
	view.DataPath = dataDir
	view.SetErrorCallback(failed)
	view.ContainsFullScreenElementChangedCallback = func(sender *edge.ICoreWebView2, _ *edge.ICoreWebView2ContainsFullScreenElementChangedEventArgs) {
		if on, err := sender.GetContainsFullScreenElement(); err == nil {
			w.fullScreen(on)
		}
	}
	view.Embed(hwnd) // handles messages until the page can load
	if c3 := view.GetController().GetICoreWebView2Controller3(); c3 != nil {
		_ = c3.PutShouldDetectMonitorScaleChanges(true) // the library turns it off
	}
	view.SetBackgroundColour(15, 26, 23, 255)
	if settings, err := view.GetSettings(); err == nil {
		_ = settings.PutIsStatusBarEnabled(false)
	}
	w.view = view
	view.Resize()
	_, _, _ = procPostMessage.Call(hwnd, wmShowUI, 0, 0) // an earlier one came too soon

	var msg [64]byte // MSG
	for {
		if r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0); int32(r) <= 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (w *uiWindow) proc(hwnd, msg, wParam, lParam uintptr) uintptr {
	if msg == wmClose {
		_, _, _ = procShowWindow.Call(hwnd, swHide) // at once, whatever is left to do
		w.quit()
		return 0
	}
	if w.view != nil {
		switch msg {
		case wmShowUI:
			w.show()
			return 0
		case wmSize:
			w.view.Resize()
		case wmMove, wmMoving:
			_ = w.view.NotifyParentWindowPositionChanged()
		case wmSetFocus:
			w.view.Focus()
		case wmDPIChanged:
			w.place(**(**rect)(unsafe.Pointer(&lParam)), swpNoActivate)
			return 0
		}
	}
	r, _, _ := procDefWindowProc.Call(hwnd, msg, wParam, lParam)
	return r
}

func (w *uiWindow) show() {
	if !w.open {
		w.view.Navigate(w.url)
		w.open = true
	}
	cmd := uintptr(swShow)
	if iconic, _, _ := procIsIconic.Call(w.hwnd); iconic != 0 {
		cmd = swRestore
	}
	_, _, _ = procShowWindow.Call(w.hwnd, cmd)
	_ = w.view.Show() // it was made in a hidden window, and stays blank otherwise
	_, _, _ = procSetForegroundWindow.Call(w.hwnd)
}

func (w *uiWindow) place(r rect, flags uintptr) {
	_, _, _ = procSetWindowPos.Call(w.hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), flags)
}

// fullScreen makes the window cover its monitor while a video is full screen.
func (w *uiWindow) fullScreen(on bool) {
	style, _, _ := procGetWindowLongPtr.Call(w.hwnd, gwlStyle)
	if !on {
		_, _, _ = procSetWindowLongPtr.Call(w.hwnd, gwlStyle, style|wsOverlapped)
		_, _, _ = procSetWindowPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&w.before)))
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0, 0x0001|0x0002|0x0004|swpFrame) // same place, new frame
		return
	}
	mon := monitorInfo{}
	mon.size = uint32(unsafe.Sizeof(mon))
	w.before.length = uint32(unsafe.Sizeof(w.before))
	_, _, _ = procGetWindowPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&w.before)))
	h, _, _ := procMonitorFromWindow.Call(w.hwnd, 2) // MONITOR_DEFAULTTONEAREST
	if ok, _, _ := procGetMonitorInfo.Call(h, uintptr(unsafe.Pointer(&mon))); ok == 0 {
		return
	}
	_, _, _ = procSetWindowLongPtr.Call(w.hwnd, gwlStyle, style&^wsOverlapped)
	w.place(mon.monitor, swpFrame)
}

// loadIcon picks the best size out of the embedded icon.ico. For Windows an .ico is
// the directory; each entry's image is at the offset it gives.
func loadIcon(size uintptr) uintptr {
	for i := range int(icon[4]) { // ICONDIR.idCount
		e := icon[6+16*i:]
		if uintptr(e[0]) < size && i < int(icon[4])-1 {
			continue
		}
		n := uint32(e[8]) | uint32(e[9])<<8 | uint32(e[10])<<16
		at := uint32(e[12]) | uint32(e[13])<<8 | uint32(e[14])<<16
		h, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&icon[at])), uintptr(n), 1, 0x00030000, size, size, 0)
		return h
	}
	return 0
}
