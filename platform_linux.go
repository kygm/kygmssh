package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// EnableEscapeCodeOutput does nothing on Linux: terminals already understand escape codes.
func EnableEscapeCodeOutput() (restore func()) {
	return func() {}
}

// TranslateConsoleReadError: on Linux the end of input really means the terminal closed.
func TranslateConsoleReadError(int, error) ([]byte, bool) {
	return nil, false
}

// LockFile blocks until it has an exclusive lock, and returns the function that releases it.
func LockFile(path string) (unlock func(), err error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() {
		unix.Flock(int(file.Fd()), unix.LOCK_UN)
		file.Close()
	}, nil
}

// ProtectProcessMemory stops crash dumps, and other programs that aren't run
// as root, from reading the unlocked vault out of memory.
func ProtectProcessMemory() {
	unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}
