package main

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

const KeyCtrlZ = 0x1a

// EnableEscapeCodeOutput lets the console show the colours and cursor
// movement that remote programs send.
func EnableEscapeCodeOutput() (restore func()) {
	outputHandle := windows.Handle(os.Stdout.Fd())
	var originalMode uint32
	if windows.GetConsoleMode(outputHandle, &originalMode) != nil {
		return func() {}
	}
	escapeCodeMode := originalMode |
		windows.ENABLE_PROCESSED_OUTPUT |
		windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING |
		windows.DISABLE_NEWLINE_AUTO_RETURN
	windows.SetConsoleMode(outputHandle, escapeCodeMode)
	return func() { windows.SetConsoleMode(outputHandle, originalMode) }
}

// TranslateConsoleReadError: Go reports Ctrl+Z typed in a Windows console as
// the end of input. In kygmssh it is just a key, which remote programs use.
func TranslateConsoleReadError(byteCount int, err error) ([]byte, bool) {
	if err == io.EOF && byteCount == 0 {
		return []byte{KeyCtrlZ}, true
	}
	return nil, false
}

// LockFile blocks until it has an exclusive lock, and returns the function that releases it.
func LockFile(path string) (unlock func(), err error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	fileHandle := windows.Handle(file.Fd())
	overlapped := new(windows.Overlapped)
	if err := windows.LockFileEx(fileHandle, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, overlapped); err != nil {
		file.Close()
		return nil, err
	}
	return func() {
		windows.UnlockFileEx(fileHandle, 0, 1, 0, overlapped)
		file.Close()
	}, nil
}

// ProtectProcessMemory does nothing on Windows: other users' programs already
// can't read this process's memory.
func ProtectProcessMemory() {}
