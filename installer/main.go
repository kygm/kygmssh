// The installer builds kygmssh and adds it to your PATH, so you can type
// kygmssh in any terminal. Run it from the kygmssh folder:
//
//	go run ./installer             install, or update to the current source
//	go run ./installer uninstall   remove the program (your vault is kept)
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const UsageText = `Usage, from the kygmssh folder:
  go run ./installer             install, or update to the current source
  go run ./installer uninstall   remove the program (your vault is kept)
`

func main() {
	os.Exit(Run(os.Args[1:]))
}

func Run(arguments []string) int {
	action := "install"
	if len(arguments) > 0 {
		action = strings.ToLower(arguments[0])
	}
	var err error
	switch action {
	case "install":
		err = Install()
	case "uninstall":
		err = Uninstall()
	default:
		fmt.Print(UsageText)
		return 1
	}
	if err != nil {
		fmt.Println("Error:", err)
		return 1
	}
	return 0
}

func Install() error {
	if err := CheckRunningFromSourceFolder(); err != nil {
		return err
	}
	installFolder, err := InstallFolder()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(installFolder, 0o755); err != nil {
		return err
	}
	programPath := filepath.Join(installFolder, ProgramFileName())

	fmt.Printf("Building kygmssh into %s\n", programPath)
	if err := BuildProgram(programPath); err != nil {
		return err
	}

	pathChanged, err := AddFolderToPath(installFolder)
	if err != nil {
		return fmt.Errorf("kygmssh is installed, but it couldn't be added to your PATH: %w", err)
	}
	if pathChanged {
		fmt.Printf("Added %s to your PATH.\n", installFolder)
	} else {
		fmt.Printf("%s is already on your PATH.\n", installFolder)
	}
	fmt.Println()
	fmt.Println("Done. Open a NEW terminal window and type: kygmssh")
	return nil
}

func Uninstall() error {
	installFolder, err := InstallFolder()
	if err != nil {
		return err
	}
	programPath := filepath.Join(installFolder, ProgramFileName())
	if err := os.Remove(programPath); err == nil {
		fmt.Printf("Removed %s\n", programPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not remove %s (close kygmssh if it is running): %w", programPath, err)
	}
	RemoveFolderIfEmpty(installFolder)

	pathChanged, err := RemoveFolderFromPath(installFolder)
	if err != nil {
		return fmt.Errorf("could not update your PATH: %w", err)
	}
	if pathChanged {
		fmt.Printf("Removed %s from your PATH.\n", installFolder)
	}
	fmt.Println("Your vault was not touched. Delete the .kygmssh folder in your user folder if you want it gone.")
	return nil
}

func CheckRunningFromSourceFolder() error {
	goModule, err := os.ReadFile("go.mod")
	if err != nil || !strings.HasPrefix(string(goModule), "module kygmssh") {
		return errors.New("run this from the kygmssh folder (the one containing go.mod)")
	}
	return nil
}

func ProgramFileName() string {
	if runtime.GOOS == "windows" {
		return "kygmssh.exe"
	}
	return "kygmssh"
}

func BuildProgram(programPath string) error {
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w", "-o", programPath, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("the build failed (if kygmssh is running, close it and try again): %w", err)
	}
	return nil
}

// RemoveFolderIfEmpty keeps the folder if anything else is in it, such as a vault kept next to the program.
func RemoveFolderIfEmpty(folder string) {
	os.Remove(folder)
}
