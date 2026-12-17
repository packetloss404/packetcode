package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/packetcode/packetcode/internal/config"
)

const terminalTitle = "PacketCode"

var (
	windowUser32          = windows.NewLazySystemDLL("user32.dll")
	findWindow            = windowUser32.NewProc("FindWindowW")
	monitorFromWindow     = windowUser32.NewProc("MonitorFromWindow")
	getMonitorInfo        = windowUser32.NewProc("GetMonitorInfoW")
	getWindowRect         = windowUser32.NewProc("GetWindowRect")
	setWindowPos          = windowUser32.NewProc("SetWindowPos")
	isZoomed              = windowUser32.NewProc("IsZoomed")
	showWindow            = windowUser32.NewProc("ShowWindow")
	setThreadDPIContext   = windowUser32.NewProc("SetThreadDpiAwarenessContext")
	getDWMWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	setConsoleTitle       = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleTitleW")
)

type windowRect struct{ left, top, right, bottom int32 }

func launchHalfScreenTerminal(cfg *config.Config, args []string) bool {
	if !cfg.Behavior.WindowsHalfScreen || !isWindowsConsole(os.Stdin) || !isWindowsConsole(os.Stdout) {
		return false
	}
	exe, exeErr := os.Executable()
	cwd, cwdErr := os.Getwd()
	if exeErr != nil || cwdErr != nil {
		return false
	}
	token := newTerminalToken()
	launchArgs := []string{"--startingDirectory", cwd, exe, terminalChildPrefix + token}
	return startHalfScreenTerminal(token, false, append(launchArgs, args...))
}

func serveTerminalBridge() bool {
	const maxRequest = 128 << 10
	payload, err := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	var request terminalBridgeRequest
	if err != nil || len(payload) > maxRequest || json.Unmarshal(payload, &request) != nil || !request.valid() {
		return false
	}
	if request.Token != "" {
		return placeOwnedTerminalWindow(request.Token, true)
	}
	wsl, err := exec.LookPath("wsl.exe")
	if err != nil {
		return false
	}
	token := newTerminalToken()
	launchArgs := []string{wsl, "--distribution", request.Distro, "--user", request.User, "--cd", request.Directory,
		"--exec", request.Program, terminalChildPrefix + token}
	return startHalfScreenTerminal(token, true, append(launchArgs, request.Args...))
}

func newTerminalToken() string {
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	return hex.EncodeToString(nonce[:])
}

func startHalfScreenTerminal(token string, right bool, launchArgs []string) bool {
	terminal, err := exec.LookPath("wt.exe")
	if err != nil || !safeTerminalArgs(launchArgs...) {
		return false
	}
	terminalArgs := []string{"--window", "new"}
	defer usePhysicalWindowCoordinates()()
	anchor := uintptr(windows.GetForegroundWindow())
	if right {
		if native := terminalWindowByTitle(terminalTitle); native != 0 {
			anchor = native
		}
	}
	if work, ok := terminalMonitorWorkArea(anchor); ok {
		half := work.half(right)
		terminalArgs = append(terminalArgs, fmt.Sprintf("--pos=%d,%d", half.left, half.top))
	}
	terminalArgs = append(terminalArgs, "new-tab", "--title", terminalWindowTitle(token), "--useApplicationTitle")
	cmd := exec.Command(terminal, append(terminalArgs, launchArgs...)...)
	if err := cmd.Start(); err != nil {
		return false
	}
	_ = cmd.Process.Release()
	return true
}

func terminalWindowTitle(token string) string { return terminalTitle + " (" + token + ")" }

func terminalWindowByTitle(title string) uintptr {
	name, _ := windows.UTF16PtrFromString(title)
	class, _ := windows.UTF16PtrFromString("CASCADIA_HOSTING_WINDOW_CLASS")
	hwnd, _, _ := findWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)))
	return hwnd
}

// Find only the dedicated window created for this invocation. Once positioned,
// restore the short tab title before starting the interactive UI.
func placeTerminalWindow(token string) bool {
	if !isWindowsConsole(os.Stdin) || !isWindowsConsole(os.Stdout) || !placeOwnedTerminalWindow(token, false) {
		return false
	}
	cleanTitle, _ := windows.UTF16PtrFromString(terminalTitle)
	// The window is already positioned even if the host ignores title changes.
	_, _, _ = setConsoleTitle.Call(uintptr(unsafe.Pointer(cleanTitle)))
	return true
}

func placeOwnedTerminalWindow(token string, right bool) bool {
	defer usePhysicalWindowCoordinates()()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hwnd := terminalWindowByTitle(terminalWindowTitle(token))
		if hwnd != 0 && placeOnHalf(hwnd, right) {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func usePhysicalWindowCoordinates() func() {
	runtime.LockOSThread()
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4).
	previous, _, _ := setThreadDPIContext.Call(^uintptr(3))
	return func() {
		if previous != 0 {
			_, _, _ = setThreadDPIContext.Call(previous)
		}
		runtime.UnlockOSThread()
	}
}

func terminalMonitorWorkArea(hwnd uintptr) (windowRect, bool) {
	const defaultToNearest = 2
	monitor, _, _ := monitorFromWindow.Call(hwnd, defaultToNearest)
	info := struct {
		size          uint32
		monitor, work windowRect
		flags         uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := getMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info.work, ok != 0
}

func (work windowRect) half(right bool) windowRect {
	middle := work.left + (work.right-work.left)/2
	if right {
		work.left = middle
	} else {
		work.right = middle
	}
	return work
}

func placeOnHalf(hwnd uintptr, right bool) bool {
	work, ok := terminalMonitorWorkArea(hwnd)
	if !ok {
		return false
	}
	work = work.half(right)
	if maximized, _, _ := isZoomed.Call(hwnd); maximized != 0 {
		const restore = 9
		// ShowWindow returns the previous visibility, not a success flag.
		_, _, _ = showWindow.Call(hwnd, restore)
	}
	var outer windowRect
	if ok, _, _ := getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&outer))); ok == 0 {
		return false
	}
	frame := outer
	// Match the visible frame to the work area, allowing for invisible
	// resize borders included in GetWindowRect.
	const extendedFrameBounds = 9
	if result, _, _ := getDWMWindowAttribute.Call(hwnd, extendedFrameBounds, uintptr(unsafe.Pointer(&frame)), unsafe.Sizeof(frame)); result != 0 || frame.right <= frame.left || frame.bottom <= frame.top {
		frame = outer
	}
	left := work.left - (frame.left - outer.left)
	top := work.top - (frame.top - outer.top)
	width := work.right - work.left + (outer.right - outer.left) - (frame.right - frame.left)
	height := work.bottom - work.top + (outer.bottom - outer.top) - (frame.bottom - frame.top)
	const noZOrderOrActivate = 0x0004 | 0x0010
	moved, _, _ := setWindowPos.Call(hwnd, 0, uintptr(left), uintptr(top), uintptr(width), uintptr(height), noZOrderOrActivate)
	return moved != 0
}
