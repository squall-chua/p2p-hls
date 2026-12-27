package main

import (
	_ "embed"
	"runtime"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

//go:embed icon.ico
var icon []byte

// startTray shows the icon that tells the User we are running and lets them quit.
func startTray(open, quit func()) {
	go func() {
		runtime.LockOSThread() // a window's messages arrive on the thread that made it
		systray.Run(func() {
			systray.SetIcon(icon)
			systray.SetTooltip("P2P HLS")
			systray.SetOnTapped(open)
			openItem := systray.AddMenuItem("Open P2P HLS", "")
			quitItem := systray.AddMenuItem("Quit", "")
			go func() {
				for {
					select {
					case <-openItem.ClickedCh:
						open()
					case <-quitItem.ClickedCh:
						systray.Quit()
						quit()
						return
					}
				}
			}()
		}, nil)
	}()
}

func showError(msg string) {
	text, _ := windows.UTF16PtrFromString(msg)
	title, _ := windows.UTF16PtrFromString("P2P HLS couldn't start")
	_, _ = windows.MessageBox(0, text, title, windows.MB_ICONERROR)
}
