package main

import "strings"

// InstallerMarker labels the PATH line added to Linux shell startup files, so uninstall can find it.
const InstallerMarker = "# Added by the kygmssh installer"

// RemoveInstallerLines removes the marker, the line after it, and the blank line before it.
func RemoveInstallerLines(contents string) string {
	lines := strings.Split(contents, "\n")
	var kept []string
	for index := 0; index < len(lines); index++ {
		if lines[index] != InstallerMarker {
			kept = append(kept, lines[index])
			continue
		}
		index++ // Skip the export line too.
		if count := len(kept); count > 0 && kept[count-1] == "" {
			kept = kept[:count-1]
		}
	}
	return strings.Join(kept, "\n")
}
