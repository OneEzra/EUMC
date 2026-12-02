package main

import (
	"syscall"
	"unsafe"
)

// keepConsoleFromFreezing turns off QuickEdit in the app's console window. With it on, a
// click inside the window starts a text selection and Windows pauses the app until a key is
// pressed, so the page looks dead. The window still shows output and still closes the app.
func keepConsoleFromFreezing() {
	k := syscall.NewLazyDLL("kernel32.dll")
	h, _, _ := k.NewProc("GetStdHandle").Call(uintptr(0xFFFFFFF6)) // STD_INPUT_HANDLE (-10)
	if h == 0 || h == ^uintptr(0) {
		return
	}
	var mode uint32
	if r, _, _ := k.NewProc("GetConsoleMode").Call(h, uintptr(unsafe.Pointer(&mode))); r == 0 {
		return
	}
	const quickEdit, extended = 0x0040, 0x0080
	_, _, _ = k.NewProc("SetConsoleMode").Call(h, uintptr((mode|extended)&^quickEdit))
}
