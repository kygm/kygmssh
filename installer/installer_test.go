package main

import (
	"path/filepath"
	"testing"
)

func TestAddToPathList(test *testing.T) {
	folder := filepath.Join("home", "user", "bin")
	other := filepath.Join("usr", "bin")
	separator := PathListSeparator

	updated, changed := AddToPathList(other, folder)
	if !changed || updated != other+separator+folder {
		test.Fatalf("got %q, %v", updated, changed)
	}
	if _, changed := AddToPathList(updated, folder+string(filepath.Separator)); changed {
		test.Fatal("added a folder that was already there (with a trailing slash)")
	}
	if updated, _ := AddToPathList("", folder); updated != folder {
		test.Fatalf("empty PATH gave %q", updated)
	}
	if updated, _ := AddToPathList(other+separator, folder); updated != other+separator+folder {
		test.Fatalf("trailing separator gave %q", updated)
	}
}

func TestRemoveFromPathList(test *testing.T) {
	folder := filepath.Join("home", "user", "bin")
	first, last := filepath.Join("usr", "bin"), filepath.Join("opt", "bin")
	separator := PathListSeparator

	updated, changed := RemoveFromPathList(first+separator+folder+separator+last, folder)
	if !changed || updated != first+separator+last {
		test.Fatalf("got %q, %v", updated, changed)
	}
	if _, changed := RemoveFromPathList(first, folder); changed {
		test.Fatal("reported a change when the folder wasn't there")
	}
}

func TestRemoveInstallerLines(test *testing.T) {
	original := "alias ll='ls -l'\n"
	withBlock := original + "\n" + InstallerMarker + "\nexport PATH=\"$HOME/.local/bin:$PATH\"\n"
	if cleaned := RemoveInstallerLines(withBlock); cleaned != original {
		test.Fatalf("got %q, want %q", cleaned, original)
	}
	if cleaned := RemoveInstallerLines(original); cleaned != original {
		test.Fatalf("changed a file without the marker: %q", cleaned)
	}
}
