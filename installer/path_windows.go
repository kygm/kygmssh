package main

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// InstallFolder is where Windows keeps programs installed for one user, so no administrator rights are needed.
func InstallFolder() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return "", errors.New("could not find your local application data folder")
	}
	return filepath.Join(localAppData, "Programs", "kygmssh"), nil
}

func AddFolderToPath(folder string) (bool, error) {
	return ChangeUserPath(func(pathList string) (string, bool) { return AddToPathList(pathList, folder) })
}

func RemoveFolderFromPath(folder string) (bool, error) {
	return ChangeUserPath(func(pathList string) (string, bool) { return RemoveFromPathList(pathList, folder) })
}

// ChangeUserPath edits your own PATH (not the system one) in the registry,
// keeping its type so entries like %USERPROFILE%\bin still work.
func ChangeUserPath(change func(pathList string) (string, bool)) (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, err
	}
	defer key.Close()

	pathList, valueType, err := key.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		pathList, valueType = "", registry.EXPAND_SZ
	} else if err != nil {
		return false, err
	}

	updatedPathList, changed := change(pathList)
	if !changed {
		return false, nil
	}
	if valueType == registry.SZ {
		err = key.SetStringValue("Path", updatedPathList)
	} else {
		err = key.SetExpandStringValue("Path", updatedPathList)
	}
	if err != nil {
		return false, err
	}
	AnnounceEnvironmentChange()
	return true, nil
}

// AnnounceEnvironmentChange tells Explorer the PATH changed, so new terminal
// windows see it without signing out.
func AnnounceEnvironmentChange() {
	const (
		BroadcastToAllWindows = 0xffff
		MessageSettingChange  = 0x001a
		AbortIfHung           = 0x0002
		TimeoutMilliseconds   = 5000
	)
	sendMessageTimeout := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	area, _ := windows.UTF16PtrFromString("Environment")
	var result uintptr
	sendMessageTimeout.Call(BroadcastToAllWindows, MessageSettingChange, 0,
		uintptr(unsafe.Pointer(area)), AbortIfHung, TimeoutMilliseconds, uintptr(unsafe.Pointer(&result)))
}
