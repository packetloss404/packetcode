package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

// TestTUIConPTY drives the same inline Bubble Tea program as --tui-fixture.
// Only the child has access to the pseudoconsole's screen buffer. Read the
// visible cells there so old output in scrollback cannot satisfy assertions.
func TestTUIConPTY(t *testing.T) {
	if flag.Arg(0) == "conpty-fixture" {
		runConPTYUI(t, func() error { return runTUIFixture("approval-tall") })
		return
	}

	size := windows.Coord{X: 100, Y: 30}
	dir := t.TempDir()
	console, input, child := startConPTY(t, size, dir)
	resize := func(w, h int16) {
		t.Helper()
		size = windows.Coord{X: w, Y: h}
		require.NoError(t, windows.ResizePseudoConsole(console, size))
	}
	key := func(sequence string) {
		t.Helper()
		_, err := io.WriteString(input, sequence)
		require.NoError(t, err)
	}
	expect := func(want ...string) {
		t.Helper()
		geometry := fmt.Sprintf("%dx%d", size.X, size.Y)
		require.EventuallyWithT(t, func(check *assert.CollectT) {
			data, err := os.ReadFile(filepath.Join(dir, "screen"))
			require.NoError(check, err)
			got, frame, _ := strings.Cut(string(data), "\n")
			require.Equal(check, geometry, got)
			for _, s := range want {
				require.Contains(check, frame, s)
			}
		}, 6*time.Second, 20*time.Millisecond)
	}

	expect("echo step 01", "❯ 1. Allow once", "3. Reject", "PgUp/PgDn")
	key("\x1b[B") // Down
	expect("❯ 2. Allow exact command")
	resize(22, 8)
	expect("echo step 01", "1. Once", "❯ 2. Session", "3. Reject", "PgUp/PgDn")
	key("\x1b[6~") // Page Down
	expect("echo step 04", "❯ 2. Session", "3. Reject")
	key("\x1b[5~") // Page Up
	expect("echo step 01", "❯ 2. Session")
	key("\x04") // Ctrl+D
	expect("echo step 04", "❯ 2. Session")
	key("\x15") // Ctrl+U
	expect("echo step 01", "❯ 2. Session")
	key("\x1b[F") // End
	expect("session rules", "❯ 2. Session")
	resize(72, 24)
	expect("echo step 80", "❯ 2. Allow exact command")
	key("\x1b[H") // Home
	expect("echo step 01", "❯ 2. Allow exact command")
	resize(9, 3)
	expect("Resize")
	resize(22, 8)
	expect("echo step 01", "❯ 2. Session")
	key("\x1b[A") // Up
	expect("❯ 1. Once")
	key("\t")
	expect("❯ 2. Session")
	key("\t")
	expect("❯ 3. Reject")
	key("\r")
	expect("output 80", "rejected")
	resize(72, 24)
	expect("output 70", "output 80", "rejected", "272K")
	key("q")
	event, err := windows.WaitForSingleObject(child, 5000)
	require.NoError(t, err)
	require.Equal(t, uint32(windows.WAIT_OBJECT_0), event)
	var exitCode uint32
	require.NoError(t, windows.GetExitCodeProcess(child, &exitCode))
	require.Zero(t, exitCode)
}

func TestTUIConPTYWelcomeResize(t *testing.T) {
	if flag.Arg(0) == "conpty-fixture" {
		runConPTYUI(t, func() error {
			model, err := app.New(app.Deps{
				Registry: provider.NewRegistry(), Tools: tools.NewRegistry(),
				Sessions: session.NewManager("sessions"), Version: "v-resize-test",
				DedicatedTerminal: true,
			})
			if err != nil {
				return err
			}
			return runInteractiveApp(model)
		})
		return
	}

	dir := t.TempDir()
	console, input, child := startConPTY(t, windows.Coord{X: 120, Y: 34}, dir)
	checkLayout := func(width, height int, large bool, draft string) {
		t.Helper()
		require.EventuallyWithT(t, func(check *assert.CollectT) {
			data, err := os.ReadFile(filepath.Join(dir, "screen"))
			require.NoError(check, err)
			geometry, frame, _ := strings.Cut(string(data), "\n")
			require.Equal(check, fmt.Sprintf("%dx%d", width, height), geometry)
			require.Contains(check, frame, draft)

			var borders, logoRows int
			logoLeft, logoRight := width, 0
			for _, row := range strings.Split(frame, "\n") {
				switch {
				case row != "" && strings.Trim(row, "─") == "":
					borders++
					require.Equal(check, strings.Repeat("─", width), row)
				case strings.ContainsRune(row, '█') || strings.ContainsRune(row, '╚') || strings.TrimSpace(row) == "packetcode":
					logoRows++
					logoLeft = min(logoLeft, len(row)-len(strings.TrimLeft(row, " ")))
					logoRight = max(logoRight, len([]rune(row)))
				}
			}
			require.Equal(check, 2, borders, "composer rules\n%s", frame)
			if large {
				require.Equal(check, 6, logoRows, "large logo\n%s", frame)
			} else {
				require.Equal(check, 1, logoRows, "compact logo\n%s", frame)
			}
			require.InDelta(check, logoLeft, width-logoRight, 1, "logo margins\n%s", frame)
		}, 6*time.Second, 20*time.Millisecond)
	}

	checkLayout(120, 34, true, "Ask packetcode anything")
	_, err := io.WriteString(input, "draft survives resize")
	require.NoError(t, err)
	for _, size := range []windows.Coord{{X: 102, Y: 30}, {X: 72, Y: 24}, {X: 121, Y: 34}} {
		require.NoError(t, windows.ResizePseudoConsole(console, size))
		checkLayout(int(size.X), int(size.Y), size.X >= 102, "draft survives resize")
	}
	_, err = io.WriteString(input, "\x03\x04") // Clear the draft and quit.
	require.NoError(t, err)
	event, err := windows.WaitForSingleObject(child, 5000)
	require.NoError(t, err)
	require.Equal(t, uint32(windows.WAIT_OBJECT_0), event)
	var exitCode uint32
	require.NoError(t, windows.GetExitCodeProcess(child, &exitCode))
	require.Zero(t, exitCode)
}

func startConPTY(t *testing.T, size windows.Coord, dir string) (windows.Handle, *os.File, windows.Handle) {
	t.Helper()
	in, input, err := os.Pipe()
	require.NoError(t, err)
	defer in.Close()
	t.Cleanup(func() { _ = input.Close() })
	output, out, err := os.Pipe()
	require.NoError(t, err)
	defer out.Close()
	t.Cleanup(func() { _ = output.Close() })

	var console windows.Handle
	require.NoError(t, windows.CreatePseudoConsole(size, windows.Handle(in.Fd()), windows.Handle(out.Fd()), 0, &console))
	t.Cleanup(func() { windows.ClosePseudoConsole(console) })
	// ConPTY writes asynchronously and can block on exit if the host is
	// no longer draining the VT stream.
	go func() { _, _ = io.Copy(io.Discard, output) }()

	attrs, err := windows.NewProcThreadAttributeList(1)
	require.NoError(t, err)
	defer attrs.Delete()
	// PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE takes the HPCON value itself.
	hpc := *(*unsafe.Pointer)(unsafe.Pointer(&console))
	require.NoError(t, attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, hpc, unsafe.Sizeof(console)))
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	exe, err := os.Executable()
	require.NoError(t, err)
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "-test.run=^" + t.Name() + "$", "--", "conpty-fixture"}))
	require.NoError(t, err)
	cwd, err := windows.UTF16PtrFromString(dir)
	require.NoError(t, err)
	var pi windows.ProcessInformation
	require.NoError(t, windows.CreateProcess(nil, args, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, cwd, &si.StartupInfo, &pi))
	_ = windows.CloseHandle(pi.Thread)
	t.Cleanup(func() {
		if event, _ := windows.WaitForSingleObject(pi.Process, 0); event == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.TerminateProcess(pi.Process, 1)
			_, _ = windows.WaitForSingleObject(pi.Process, 5000)
		}
		_ = windows.CloseHandle(pi.Process)
	})
	return console, input, pi.Process
}

func runConPTYUI(t *testing.T, run func() error) {
	// A redirected Go test runner can leave pipes in the child's
	// standard handles. Open its attached console devices explicitly.
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	require.NoError(t, err)
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	require.NoError(t, err)
	require.NoError(t, windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(in.Fd())))
	require.NoError(t, windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(out.Fd())))
	os.Stdin, os.Stdout = in, out
	require.True(t, isWindowsConsole(os.Stdout))
	require.NoError(t, configureTUIColor("auto", true))
	stop := make(chan struct{})
	defer close(stop)
	go captureConsole(stop)
	require.NoError(t, run())
}

// Use CHAR_INFO cells so wide glyphs elsewhere in the frame don't
// shift the columns or change the number of characters returned.
func captureConsole(stop <-chan struct{}) {
	read := windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleOutputW")
	stdout := windows.Handle(os.Stdout.Fd())
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		var info windows.ConsoleScreenBufferInfo
		if err := windows.GetConsoleScreenBufferInfo(stdout, &info); err != nil {
			continue
		}
		rect := info.Window
		w, h := int(rect.Right-rect.Left+1), int(rect.Bottom-rect.Top+1)
		if w < 1 || h < 1 {
			continue
		}
		type charInfo struct{ char, _ uint16 }
		cells := make([]charInfo, w*h)
		size := uintptr(w) | uintptr(h)<<16
		ok, _, _ := read.Call(uintptr(stdout), uintptr(unsafe.Pointer(&cells[0])), size, 0, uintptr(unsafe.Pointer(&rect)))
		if ok == 0 || rect != info.Window {
			continue
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%dx%d\n", w, h)
		line := make([]uint16, w)
		for i := 0; i < len(cells); i += w {
			for j := range line {
				line[j] = cells[i+j].char
			}
			b.WriteString(strings.TrimRight(string(utf16.Decode(line)), " "))
			b.WriteByte('\n')
		}
		frame := b.String()
		if frame != last && os.WriteFile("screen", []byte(frame), 0o600) == nil {
			last = frame
		}
	}
}
