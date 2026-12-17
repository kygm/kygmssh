// kygmssh keeps machine addresses and passwords in an encrypted vault and
// logs in to them over SSH.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/term"
)

const (
	Version       = "1.0.0"
	VaultFileName = "kygmssh.vault"
)

func main() {
	os.Exit(RunProgram(os.Args[1:]))
}

func RunProgram(arguments []string) int {
	commandLine := strings.Join(arguments, " ")
	switch strings.ToLower(commandLine) {
	case "help", "-h", "--help", "/?", "-help", "/help":
		fmt.Print(UsageText)
		return 0
	case "version", "--version", "-v":
		fmt.Println("kygmssh", Version)
		return 0
	}

	inputHandle, outputHandle := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(inputHandle) || !term.IsTerminal(outputHandle) {
		fmt.Fprintln(os.Stderr, "kygmssh needs to run in a console window, not with its input or output redirected.")
		return 1
	}
	ProtectProcessMemory()
	restoreOutputMode := EnableEscapeCodeOutput()
	originalInputMode, err := term.MakeRaw(inputHandle)
	if err != nil {
		fmt.Fprintln(os.Stderr, "kygmssh could not set up the console:", err)
		return 1
	}
	restoreConsole := func() {
		term.Restore(inputHandle, originalInputMode)
		restoreOutputMode()
	}
	defer restoreConsole()
	RestoreConsoleWhenStopped(restoreConsole)

	keyboard := NewKeyboard(os.Stdin, TranslateConsoleReadError)
	console := NewConsole(keyboard, os.Stdout, func() (int, int) {
		width, height, err := term.GetSize(outputHandle)
		if err != nil {
			return 0, 0
		}
		return width, height
	})

	vaultPath, err := FindVault()
	if err != nil {
		console.Printf("%s\n", ToSentence(err.Error()))
		return 1
	}
	app := &App{
		Console:                console,
		VaultPath:              vaultPath,
		ConnectToMachine:       Connect,
		ChooseNewVaultLocation: func() (string, error) { return ChooseVaultLocation(console) },
	}
	if err := app.Run(commandLine); err != nil {
		if err != ErrCancelled {
			console.Printf("%s\n", ToSentence(err.Error()))
		}
		return 1
	}
	return 0
}

func RestoreConsoleWhenStopped(restoreConsole func()) {
	stopSignals := make(chan os.Signal, 1)
	signal.Notify(stopSignals, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-stopSignals
		restoreConsole()
		os.Exit(1)
	}()
}

func ProgramFolder() string {
	programPath, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(ResolveSymlinks(programPath))
}

func UserFolderVaultPath() (string, error) {
	homeFolder, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("could not find your user folder")
	}
	return filepath.Join(homeFolder, ".kygmssh", VaultFileName), nil
}

// FindVault prefers a vault next to the program (portable use), then the one
// in the user folder. If neither exists it returns the user folder path, and
// the user is asked where to create the vault before anything is written.
func FindVault() (string, error) {
	if programFolder := ProgramFolder(); programFolder != "" {
		portablePath := filepath.Join(programFolder, VaultFileName)
		if FileExists(portablePath) {
			return ResolveSymlinks(portablePath), nil
		}
	}
	userFolderPath, err := UserFolderVaultPath()
	if err != nil {
		return "", err
	}
	return ResolveSymlinks(userFolderPath), nil
}

// ResolveSymlinks makes saving replace the real file rather than a link to it.
func ResolveSymlinks(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ChooseVaultLocation(console *Console) (string, error) {
	userFolderPath, err := UserFolderVaultPath()
	if err != nil {
		return "", err
	}
	portablePath := filepath.Join(ProgramFolder(), VaultFileName)
	console.Printf("No vault found. Where should kygmssh keep it?\n")
	console.Printf("  1  Your user folder:      %s\n", userFolderPath)
	console.Printf("  2  Next to this program:  %s\n", portablePath)
	console.Printf("     (choose 2 to carry kygmssh and its vault together, e.g. on a USB stick)\n")
	for {
		choice, err := console.Ask("Choose 1 or 2", "1")
		if err != nil {
			return "", err
		}
		switch choice {
		case "1":
			return userFolderPath, nil
		case "2":
			return portablePath, nil
		}
	}
}

const UsageText = `kygmssh - saved SSH logins in an encrypted vault

Start it and type commands at the KYGMSSH> prompt:
  kygmssh

Or run one command directly:
  kygmssh connect web01
  kygmssh list

Commands:
  list                     Show all machines
  add [name]               Add a machine
  connect <name or #>      Log in to a machine
  show <name>              Show a machine's details
  show password <name>     Show a saved password
  edit <name>              Change a machine's details
  remove <name>            Delete a machine
  forget identity <name>   Forget a server's approved identity
  export [file]            Save an encrypted copy of the vault
  import [file]            Merge machines from an exported copy
  change password          Change the master password
  lock                     Lock now
  help                     Show the commands
  exit                     Leave kygmssh

The vault is kygmssh.vault next to this program if one is there, otherwise
in .kygmssh in your user folder.
`
