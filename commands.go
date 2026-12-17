package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

const (
	MinimumMasterPasswordLength = 12
	Prompt                      = "KYGMSSH> "
)

// A variable so tests can shorten it.
var IdleLockAfter = 10 * time.Minute

var ErrExit = errors.New("exit")

type App struct {
	Console                *Console
	VaultPath              string
	Vault                  *Vault
	ChooseNewVaultLocation func() (string, error)
	ConnectToMachine       func(console *Console, machine Machine) (*LoginResult, error)
}

// CommandArguments holds what was typed after the command name, both split
// into words and as the original text (file paths can contain spaces).
type CommandArguments struct {
	Words []string
	Text  string
}

type Command struct {
	Name        string
	Usage       string
	Description string
	Run         func(app *App, arguments CommandArguments) error
}

var AllCommands []Command

func init() {
	AllCommands = []Command{
		{"list", "list", "Show all machines", (*App).ListMachines},
		{"add", "add [name]", "Add a machine; you'll be asked for the details", (*App).AddMachine},
		{"connect", "connect <name or number>", "Log in to a machine", (*App).ConnectToNamedMachine},
		{"show", "show <name>", "Show a machine's details (password hidden)", (*App).ShowMachine},
		{"show password", "show password <name>", "Show a machine's saved password", nil},
		{"edit", "edit <name>", "Change a machine's details", (*App).EditMachine},
		{"remove", "remove <name>", "Delete a machine", (*App).RemoveMachine},
		{"forget", "forget identity <name>", "Forget a server's approved identity (after a reinstall)", (*App).ForgetIdentity},
		{"export", "export [file]", "Save an encrypted copy of the vault", (*App).ExportVault},
		{"import", "import [file]", "Merge machines from an exported copy", (*App).ImportVault},
		{"change", "change password", "Change the master password", (*App).ChangeMasterPassword},
		{"lock", "lock", "Lock now; the master password is needed to continue", (*App).LockNow},
		{"help", "help", "Show this list", (*App).ShowHelp},
		{"exit", "exit", "Leave kygmssh", nil},
	}
}

// FindCommand accepts a command's full name or any unambiguous start of it.
func FindCommand(word string) (*Command, error) {
	word = strings.ToLower(word)
	if word == "quit" {
		word = "exit"
	}
	var matches []*Command
	for index := range AllCommands {
		command := &AllCommands[index]
		isHelpOnlyEntry := strings.Contains(command.Name, " ")
		if isHelpOnlyEntry {
			continue
		}
		if command.Name == word {
			return command, nil
		}
		if strings.HasPrefix(command.Name, word) {
			matches = append(matches, command)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return nil, fmt.Errorf("unknown command %q. Type help to see the commands", word)
	}
	names := make([]string, len(matches))
	for index, command := range matches {
		names[index] = command.Name
	}
	return nil, fmt.Errorf("%q could mean %s. Type a few more letters", word, strings.Join(names, " or "))
}

// IsKeyword reports whether text is keyword or a start of it at least two letters long ("pass").
func IsKeyword(text, keyword string) bool {
	return len(text) >= 2 && strings.HasPrefix(keyword, strings.ToLower(text))
}

func ToSentence(message string) string {
	if message == "" {
		return message
	}
	characters := []rune(message)
	characters[0] = unicode.ToUpper(characters[0])
	message = string(characters)
	if !strings.HasSuffix(message, ".") && !strings.HasSuffix(message, "?") {
		message += "."
	}
	return message
}

func Plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// ---------------------------------------------------------------------------
// Main loop

// Run runs singleCommand if given, otherwise the interactive prompt.
func (app *App) Run(singleCommand string) error {
	if app.Vault == nil {
		if err := app.Unlock(); err != nil {
			return err
		}
	}
	defer app.LockVaultIfOpen()

	if singleCommand != "" {
		if err := app.Execute(singleCommand); err != ErrExit {
			return err
		}
		return nil
	}

	app.Console.Printf("Type help to see the commands.\n\n")
	for {
		line, err := app.Console.ReadCommand(Prompt)
		if err == ErrIdle {
			err = app.LockAfterIdle()
		} else if err != nil {
			return nil // Ctrl+C at the main prompt, or the input closed.
		} else if line != "" {
			err = app.ExecuteAndReport(line)
		}
		if err == ErrExit {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// ExecuteAndReport shows a command's error to the user. It returns only
// errors that end the program.
func (app *App) ExecuteAndReport(line string) error {
	err := app.Execute(line)
	switch {
	case err == ErrExit:
		return err
	case err == ErrIdle:
		return app.LockAfterIdle()
	case err == ErrCancelled:
		app.Console.Printf("Cancelled.\n")
	case err != nil:
		app.Console.Printf("%s\n", ToSentence(err.Error()))
	}
	app.Console.Printf("\n")
	return nil
}

func (app *App) Execute(line string) error {
	commandName, argumentText, _ := strings.Cut(strings.TrimSpace(line), " ")
	argumentText = strings.TrimSpace(argumentText)
	command, err := FindCommand(commandName)
	if err != nil {
		return err
	}
	if command.Name == "exit" {
		return ErrExit
	}
	return command.Run(app, CommandArguments{Words: strings.Fields(argumentText), Text: argumentText})
}

// ---------------------------------------------------------------------------
// Locking and unlocking

func (app *App) Unlock() error {
	app.Console.Keyboard.IdleTimeout = 0
	if !FileExists(app.VaultPath) {
		return app.CreateNewVault()
	}
	app.Console.Printf("kygmssh - vault: %s\n", app.VaultPath)
	for {
		password, err := app.Console.AskSecret("Master password")
		if err != nil {
			return err
		}
		app.Console.ShowProgress("Unlocking...")
		vault, err := OpenVault(app.VaultPath, password)
		Wipe(password)
		app.Console.ClearProgress()
		if err == ErrWrongPasswordOrDamaged {
			app.Console.Printf("Wrong password, or the vault file is damaged.\n")
			continue
		}
		if err != nil {
			return fmt.Errorf("could not open %s: %w", app.VaultPath, err)
		}
		app.Vault = vault
		app.Console.Keyboard.IdleTimeout = IdleLockAfter
		machineCount := len(vault.Machines)
		app.Console.Printf("Unlocked. %d machine%s saved.\n", machineCount, Plural(machineCount))
		return nil
	}
}

func (app *App) CreateNewVault() error {
	if app.ChooseNewVaultLocation != nil {
		path, err := app.ChooseNewVaultLocation()
		if err != nil {
			return err
		}
		app.VaultPath = path
	}
	app.Console.Printf("\nChoose a master password. It protects everything in the vault.\n")
	app.Console.Printf("It can NOT be recovered if you forget it. Several random words work well.\n")
	password, err := app.Console.AskNewPassword("New master password", MinimumMasterPasswordLength)
	if err != nil {
		return err
	}
	app.Console.ShowProgress("Creating the vault...")
	vault, err := CreateVault(app.VaultPath, password)
	Wipe(password)
	app.Console.ClearProgress()
	if err != nil {
		return fmt.Errorf("could not create the vault: %w", err)
	}
	app.Vault = vault
	app.Console.Keyboard.IdleTimeout = IdleLockAfter
	app.Console.Printf("Created %s\nType add to add your first machine.\n", app.VaultPath)
	return nil
}

func (app *App) LockVaultIfOpen() {
	if app.Vault != nil {
		app.Vault.Lock()
		app.Vault = nil
	}
}

func (app *App) LockAndUnlockAgain(reason string) error {
	app.LockVaultIfOpen()
	app.Console.History.Clear()
	app.Console.ClearScreenAndScrollback()
	app.Console.Printf("%s\n", reason)
	return app.Unlock()
}

func (app *App) LockAfterIdle() error {
	return app.LockAndUnlockAgain(fmt.Sprintf("Locked after %d minutes without use.", int(IdleLockAfter.Minutes())))
}

func (app *App) LockNow(CommandArguments) error {
	return app.LockAndUnlockAgain("Locked.")
}

// ---------------------------------------------------------------------------
// Helpers shared by the commands

// PickMachine uses the name or number given with the command, or asks for one.
func (app *App) PickMachine(arguments []string) (int, error) {
	if len(app.Vault.Machines) == 0 {
		return -1, errors.New("there are no machines yet. Type add to add one")
	}
	if len(arguments) > 0 {
		return FindMachine(app.Vault.Machines, arguments[0])
	}
	app.ListMachines(CommandArguments{})
	nameOrNumber, err := app.Console.Ask("Machine name or number", "")
	if err != nil {
		return -1, err
	}
	if nameOrNumber == "" {
		return -1, ErrCancelled
	}
	return FindMachine(app.Vault.Machines, nameOrNumber)
}

func (app *App) AskUntilValid(question, defaultAnswer string, validate func(answer string) error) (string, error) {
	for {
		answer, err := app.Console.Ask(question, defaultAnswer)
		if err != nil {
			return "", err
		}
		if err := validate(answer); err != nil {
			app.Console.Printf("%s\n", ToSentence(err.Error()))
			continue
		}
		return answer, nil
	}
}

// ValidateNewName checks the name is valid and not used by any machine except the one at skipIndex.
func (app *App) ValidateNewName(name string, skipIndex int) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	for index, machine := range app.Vault.Machines {
		if index != skipIndex && strings.EqualFold(machine.Name, name) {
			return fmt.Errorf("there is already a machine called %s", machine.Name)
		}
	}
	return nil
}

// AskAddressAndPort accepts "host" or "host:port", and only asks for the port if it wasn't given.
func (app *App) AskAddressAndPort(currentAddress string, currentPort int) (string, int, error) {
	answer, err := app.AskUntilValid("Address (host name or IP)", currentAddress, func(answer string) error {
		_, _, err := SplitAddress(answer)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	address, port, _ := SplitAddress(answer)
	if port != 0 {
		return address, port, nil
	}
	portAnswer, err := app.AskUntilValid("Port", strconv.Itoa(currentPort), ValidatePort)
	if err != nil {
		return "", 0, err
	}
	port, _ = strconv.Atoi(portAnswer)
	return address, port, nil
}

// AskMachinePassword returns "" if the user just presses Enter and allowEmpty is true.
func (app *App) AskMachinePassword(prompt string, allowEmpty bool) (string, error) {
	for {
		typed, err := app.Console.AskSecret(prompt)
		if err != nil {
			return "", err
		}
		password := string(typed)
		Wipe(typed)
		if password == "" && !allowEmpty {
			app.Console.Printf("Type a password, or Ctrl+C to cancel.\n")
			continue
		}
		if err := ValidateMachinePassword(password); err != nil {
			app.Console.Printf("%s\n", ToSentence(err.Error()))
			continue
		}
		return password, nil
	}
}

// UpdateMachine finds the machine again by name, so the change can't land on the wrong one.
func (app *App) UpdateMachine(name string, change func(machine *Machine)) error {
	return app.Vault.Update(func(machines []Machine) ([]Machine, error) {
		index, err := FindMachine(machines, name)
		if err != nil {
			return nil, err
		}
		change(&machines[index])
		return machines, nil
	})
}

// AskFilePath uses the path typed with the command, or asks for one.
func (app *App) AskFilePath(typedPath, question string) (string, error) {
	path := typedPath
	if path == "" {
		var err error
		if path, err = app.Console.Ask(question, ""); err != nil {
			return "", err
		}
		if path == "" {
			return "", ErrCancelled
		}
	}
	path = strings.Trim(strings.TrimSpace(path), `"'`)
	startsWithHomeFolder := path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`)
	if startsWithHomeFolder {
		if homeFolder, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(homeFolder, path[1:])
		}
	}
	return filepath.Abs(path)
}

func FormatTable(header string, rows []string) string {
	var buffer bytes.Buffer
	table := tabwriter.NewWriter(&buffer, 0, 0, 3, ' ', 0)
	if header != "" {
		fmt.Fprintln(table, header)
	}
	for _, row := range rows {
		fmt.Fprintln(table, row)
	}
	table.Flush()
	return buffer.String()
}

// ---------------------------------------------------------------------------
// Commands

func (app *App) ShowHelp(CommandArguments) error {
	rows := make([]string, len(AllCommands))
	for index, command := range AllCommands {
		rows[index] = "  " + command.Usage + "\t" + command.Description
	}
	app.Console.Printf("%s\nCommands can be shortened (con nas = connect nas). Ctrl+C cancels a question.\n", FormatTable("", rows))
	return nil
}

func (app *App) ListMachines(CommandArguments) error {
	if len(app.Vault.Machines) == 0 {
		app.Console.Printf("No machines yet. Type add to add one.\n")
		return nil
	}
	rows := make([]string, len(app.Vault.Machines))
	for index, machine := range app.Vault.Machines {
		passwordState := "not saved"
		if machine.Password != "" {
			passwordState = "saved"
		}
		rows[index] = fmt.Sprintf("  %d\t%s\t%s\t%s\t%s", index+1, machine.Name, machine.HostAndPort(false), machine.User, passwordState)
	}
	app.Console.Printf("%s", FormatTable("  #\tName\tAddress\tUser\tPassword", rows))
	return nil
}

func (app *App) AddMachine(arguments CommandArguments) error {
	var machine Machine
	var err error
	validateName := func(name string) error { return app.ValidateNewName(name, -1) }

	if len(arguments.Words) > 0 {
		machine.Name = arguments.Words[0]
		if err := validateName(machine.Name); err != nil {
			return err
		}
	} else if machine.Name, err = app.AskUntilValid("Name (short, like web01)", "", validateName); err != nil {
		return err
	}
	if machine.Address, machine.Port, err = app.AskAddressAndPort("", DefaultSshPort); err != nil {
		return err
	}
	if machine.User, err = app.AskUntilValid("User name", "", ValidateUser); err != nil {
		return err
	}
	if machine.Password, err = app.AskMachinePassword("Password (or just Enter to type it at each login)", true); err != nil {
		return err
	}

	err = app.Vault.Update(func(machines []Machine) ([]Machine, error) {
		return append(machines, machine), validateName(machine.Name)
	})
	if err != nil {
		return err
	}
	app.Console.Printf("Added %s. Type connect %s to log in.\n", machine.Name, machine.Name)
	return nil
}

func (app *App) ConnectToNamedMachine(arguments CommandArguments) error {
	index, err := app.PickMachine(arguments.Words)
	if err != nil {
		return err
	}
	machine := app.Vault.Machines[index]
	app.Console.Printf("Connecting to %s (%s)...\n", machine.Name, machine.Target())
	login, err := app.ConnectToMachine(app.Console, machine)

	if login != nil && login.ApprovedHostKey != "" {
		app.SaveApprovedHostKey(machine.Name, login.ApprovedHostKey)
	}
	if err == ErrIdentityChanged {
		app.WarnIdentityChanged(machine.Name)
		return nil
	}
	if err != nil {
		return err
	}
	defer login.Client.Close()

	if login.PasswordWasTyped && login.Password != "" {
		if err := app.OfferToSavePassword(machine, login.Password); err != nil {
			return err
		}
	}
	login.Password = ""

	app.Console.Printf("Connected to %s.\n", machine.Name)
	err = RunShell(app.Console, login.Client)
	app.Console.ResetLineEditor()
	if err != nil {
		return err
	}
	app.Console.Printf("Disconnected from %s.\n", machine.Name)
	return nil
}

func (app *App) SaveApprovedHostKey(machineName, hostKey string) {
	err := app.UpdateMachine(machineName, func(machine *Machine) { machine.HostKey = hostKey })
	if err != nil {
		app.Console.Printf("Couldn't save the server's identity: %s\n", ToSentence(err.Error()))
	}
}

func (app *App) WarnIdentityChanged(machineName string) {
	app.Console.Printf("\nWARNING: %s is NOT presenting the identity you approved before.\n", machineName)
	app.Console.Printf("Someone may be intercepting the connection, so no password was sent.\n")
	app.Console.Printf("If you know the server was reinstalled or its keys were replaced, type: forget identity %s\n", machineName)
}

func (app *App) OfferToSavePassword(machine Machine, workingPassword string) error {
	question := "Save this password for " + machine.Name
	if machine.Password != "" {
		question = "The saved password didn't work but this one did. Replace the saved password"
	}
	save, err := app.Console.AskYesNo(question)
	if err != nil || !save {
		return err
	}
	err = app.UpdateMachine(machine.Name, func(saved *Machine) { saved.Password = workingPassword })
	if err != nil {
		app.Console.Printf("Couldn't save the password: %s\n", ToSentence(err.Error()))
		return nil
	}
	app.Console.Printf("Saved.\n")
	return nil
}

func (app *App) ShowMachine(arguments CommandArguments) error {
	words := arguments.Words
	revealPassword := len(words) > 0 && IsKeyword(words[0], "password")
	if revealPassword {
		words = words[1:]
	}
	index, err := app.PickMachine(words)
	if err != nil {
		return err
	}
	machine := app.Vault.Machines[index]

	if revealPassword {
		if machine.Password == "" {
			app.Console.Printf("No password is saved for %s.\n", machine.Name)
		} else {
			app.Console.Printf("Password for %s: %s\n", machine.Name, machine.Password)
		}
		return nil
	}

	passwordState := "not saved"
	if machine.Password != "" {
		passwordState = "saved (type: show password " + machine.Name + ")"
	}
	identity := "not approved yet (you'll be asked at the first login)"
	if hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(machine.HostKey)); err == nil {
		identity = hostKey.Type() + " " + ssh.FingerprintSHA256(hostKey)
	}
	app.Console.Printf("  Name:      %s\n", machine.Name)
	app.Console.Printf("  Address:   %s\n", machine.Address)
	app.Console.Printf("  Port:      %d\n", machine.Port)
	app.Console.Printf("  User:      %s\n", machine.User)
	app.Console.Printf("  Password:  %s\n", passwordState)
	app.Console.Printf("  Identity:  %s\n", identity)
	return nil
}

func (app *App) EditMachine(arguments CommandArguments) error {
	index, err := app.PickMachine(arguments.Words)
	if err != nil {
		return err
	}
	original := app.Vault.Machines[index]
	edited := original
	app.Console.Printf("Press Enter to keep the value in [brackets].\n")

	validateName := func(name string) error { return app.ValidateNewName(name, index) }
	if edited.Name, err = app.AskUntilValid("Name", original.Name, validateName); err != nil {
		return err
	}
	if edited.Address, edited.Port, err = app.AskAddressAndPort(original.Address, original.Port); err != nil {
		return err
	}
	if edited.User, err = app.AskUntilValid("User name", original.User, ValidateUser); err != nil {
		return err
	}
	if edited.Password, err = app.AskEditedPassword(original.Password); err != nil {
		return err
	}
	addressChanged := edited.Address != original.Address || edited.Port != original.Port
	if addressChanged {
		edited.HostKey = ""
	}

	err = app.Vault.Update(func(machines []Machine) ([]Machine, error) {
		currentIndex, err := FindMachine(machines, original.Name)
		if err != nil {
			return nil, err
		}
		machines[currentIndex] = edited
		return machines, nil
	})
	if err != nil {
		return err
	}
	app.Console.Printf("Saved %s.\n", edited.Name)
	if addressChanged && original.HostKey != "" {
		app.Console.Printf("The address changed, so you'll be asked to approve the server's identity at the next login.\n")
	}
	return nil
}

func (app *App) AskEditedPassword(currentPassword string) (string, error) {
	if currentPassword == "" {
		savePassword, err := app.Console.AskYesNo("Save a password now")
		if err != nil || !savePassword {
			return "", err
		}
		return app.AskMachinePassword("New password", false)
	}

	choices := []string{"keep", "change", "remove"}
	isChoice := func(answer string) error {
		for _, choice := range choices {
			if answer != "" && strings.HasPrefix(choice, strings.ToLower(answer)) {
				return nil
			}
		}
		return errors.New("type keep, change or remove")
	}
	answer, err := app.AskUntilValid("Saved password: keep, change or remove", "keep", isChoice)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(answer)[0] {
	case 'c':
		return app.AskMachinePassword("New password", false)
	case 'r':
		return "", nil
	}
	return currentPassword, nil
}

func (app *App) RemoveMachine(arguments CommandArguments) error {
	index, err := app.PickMachine(arguments.Words)
	if err != nil {
		return err
	}
	machine := app.Vault.Machines[index]
	confirmed, err := app.Console.AskYesNo(fmt.Sprintf("Remove %s (%s)? This can't be undone", machine.Name, machine.Target()))
	if err != nil || !confirmed {
		return err
	}
	err = app.Vault.Update(func(machines []Machine) ([]Machine, error) {
		currentIndex, err := FindMachine(machines, machine.Name)
		if err != nil {
			return nil, err
		}
		return append(machines[:currentIndex], machines[currentIndex+1:]...), nil
	})
	if err != nil {
		return err
	}
	app.Console.Printf("Removed %s.\n", machine.Name)
	return nil
}

func (app *App) ForgetIdentity(arguments CommandArguments) error {
	words := arguments.Words
	if len(words) > 0 && IsKeyword(words[0], "identity") {
		words = words[1:]
	}
	index, err := app.PickMachine(words)
	if err != nil {
		return err
	}
	machine := app.Vault.Machines[index]
	if machine.HostKey == "" {
		app.Console.Printf("No identity is saved for %s.\n", machine.Name)
		return nil
	}
	if err := app.UpdateMachine(machine.Name, func(saved *Machine) { saved.HostKey = "" }); err != nil {
		return err
	}
	app.Console.Printf("Forgot %s's identity. At the next login you'll be shown the new one to approve.\n", machine.Name)
	return nil
}

func (app *App) ExportVault(arguments CommandArguments) error {
	path, err := app.AskFilePath(arguments.Text, "Export to (file or folder)")
	if err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		path = filepath.Join(path, "kygmssh-export.vault")
	}
	if existing, err := os.Stat(path); err == nil {
		if vaultInfo, err := os.Stat(app.VaultPath); err == nil && os.SameFile(existing, vaultInfo) {
			return errors.New("that is the vault itself. Choose another file")
		}
		replace, err := app.Console.AskYesNo(path + " already exists. Replace it")
		if err != nil || !replace {
			return err
		}
	}

	useMasterPassword, err := app.Console.AskYesNo("Protect the copy with your current master password")
	if err != nil {
		return err
	}
	var exportPassword []byte
	if !useMasterPassword {
		if exportPassword, err = app.Console.AskNewPassword("Password for the copy", MinimumMasterPasswordLength); err != nil {
			return err
		}
		defer Wipe(exportPassword)
	}
	if err := app.Vault.Export(path, exportPassword); err != nil {
		return fmt.Errorf("could not export: %w", err)
	}
	machineCount := len(app.Vault.Machines)
	app.Console.Printf("Exported %d machine%s to %s\n", machineCount, Plural(machineCount), path)
	app.Console.Printf("The copy is encrypted. Open it with: import %s\n", path)
	return nil
}

func (app *App) ImportVault(arguments CommandArguments) error {
	path, err := app.AskFilePath(arguments.Text, "File to import")
	if err != nil {
		return err
	}
	askPassword := func() ([]byte, error) { return app.Console.AskSecret("Password for that file") }
	incoming, err := app.Vault.ReadExportedVault(path, askPassword)
	if err == ErrWrongPasswordOrDamaged {
		return errors.New("wrong password, or the file is damaged")
	}
	if err != nil {
		return err
	}

	merged := append([]Machine(nil), app.Vault.Machines...)
	addedCount, replacedCount, unchangedCount := 0, 0, 0
	for _, machine := range incoming {
		existingIndex, _ := FindMachine(merged, machine.Name)
		switch {
		case existingIndex < 0:
			merged = append(merged, machine)
			addedCount++
		case merged[existingIndex] == machine:
			unchangedCount++
		default:
			replace, err := app.Console.AskYesNo(machine.Name + " already exists here and is different. Replace it with the imported one")
			if err != nil {
				return err
			}
			if replace {
				merged[existingIndex] = machine
				replacedCount++
			}
		}
	}
	if addedCount+replacedCount > 0 {
		err := app.Vault.Update(func([]Machine) ([]Machine, error) { return merged, nil })
		if err != nil {
			return err
		}
	}
	app.Console.Printf("Imported: %d added, %d replaced, %d already here.\n", addedCount, replacedCount, unchangedCount)
	return nil
}

func (app *App) ChangeMasterPassword(arguments CommandArguments) error {
	if len(arguments.Words) > 0 && !IsKeyword(arguments.Words[0], "password") {
		return errors.New("did you mean: change password")
	}
	currentPassword, err := app.Console.AskSecret("Current master password")
	if err != nil {
		return err
	}
	app.Console.ShowProgress("Checking...")
	isCorrect := app.Vault.IsMasterPassword(currentPassword)
	Wipe(currentPassword)
	app.Console.ClearProgress()
	if !isCorrect {
		return errors.New("that isn't the current master password")
	}

	newPassword, err := app.Console.AskNewPassword("New master password", MinimumMasterPasswordLength)
	if err != nil {
		return err
	}
	defer Wipe(newPassword)
	app.Console.ShowProgress("Re-encrypting...")
	err = app.Vault.ChangePassword(newPassword)
	app.Console.ClearProgress()
	if err != nil {
		return err
	}
	app.Console.Printf("Master password changed. The vault and its backup use the new one.\n")
	app.Console.Printf("Copies you exported earlier still open with the old password.\n")
	return nil
}
