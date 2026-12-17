package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const PathListSeparator = string(os.PathListSeparator)

// SamePath ignores letter case on Windows, where paths aren't case-sensitive, and a trailing slash.
func SamePath(first, second string) bool {
	first = strings.TrimRight(filepath.Clean(first), `\/`)
	second = strings.TrimRight(filepath.Clean(second), `\/`)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(first, second)
	}
	return first == second
}

func PathListContains(pathList, folder string) bool {
	for _, entry := range strings.Split(pathList, PathListSeparator) {
		if entry != "" && SamePath(entry, folder) {
			return true
		}
	}
	return false
}

func AddToPathList(pathList, folder string) (string, bool) {
	if PathListContains(pathList, folder) {
		return pathList, false
	}
	pathList = strings.TrimRight(pathList, PathListSeparator)
	if pathList == "" {
		return folder, true
	}
	return pathList + PathListSeparator + folder, true
}

func RemoveFromPathList(pathList, folder string) (string, bool) {
	var kept []string
	removed := false
	for _, entry := range strings.Split(pathList, PathListSeparator) {
		if entry != "" && SamePath(entry, folder) {
			removed = true
			continue
		}
		kept = append(kept, entry)
	}
	return strings.Join(kept, PathListSeparator), removed
}
