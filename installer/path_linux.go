package main

import (
	"os"
	"path/filepath"
	"strings"
)

// InstallFolder is the usual place for programs installed for one user, so sudo isn't needed.
func InstallFolder() (string, error) {
	homeFolder, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(homeFolder, ".local", "bin"), nil
}

// ShellStartupFiles are the files shells read when a terminal opens. Each
// one that exists gets the PATH line; ~/.profile is created if none exist.
func ShellStartupFiles() []string {
	homeFolder, _ := os.UserHomeDir()
	var existing []string
	for _, name := range []string{".bashrc", ".zshrc", ".profile"} {
		path := filepath.Join(homeFolder, name)
		if _, err := os.Stat(path); err == nil {
			existing = append(existing, path)
		}
	}
	if len(existing) == 0 {
		existing = append(existing, filepath.Join(homeFolder, ".profile"))
	}
	return existing
}

func PathExportLine(folder string) string {
	homeFolder, _ := os.UserHomeDir()
	if relative, err := filepath.Rel(homeFolder, folder); err == nil && !strings.HasPrefix(relative, "..") {
		folder = "$HOME/" + filepath.ToSlash(relative)
	}
	return `export PATH="` + folder + `:$PATH"`
}

// AddFolderToPath does nothing when the folder is already on PATH, which most
// distributions arrange for ~/.local/bin.
func AddFolderToPath(folder string) (bool, error) {
	if PathListContains(os.Getenv("PATH"), folder) {
		return false, nil
	}
	block := "\n" + InstallerMarker + "\n" + PathExportLine(folder) + "\n"
	changed := false
	for _, path := range ShellStartupFiles() {
		contents, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return changed, err
		}
		if strings.Contains(string(contents), InstallerMarker) {
			continue
		}
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return changed, err
		}
		_, err = file.WriteString(block)
		file.Close()
		if err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// RemoveFolderFromPath removes only the lines this installer added.
func RemoveFolderFromPath(string) (bool, error) {
	changed := false
	for _, path := range ShellStartupFiles() {
		contents, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(contents), InstallerMarker) {
			continue
		}
		cleaned := RemoveInstallerLines(string(contents))
		if err := os.WriteFile(path, []byte(cleaned), 0o644); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}
