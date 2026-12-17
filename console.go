package main

// The console stays in raw mode for as long as kygmssh runs. One background
// goroutine reads every keystroke into a channel. Prompts take keys from it
// through x/term's line editor, and an SSH session takes them directly, so no
// keystroke is lost or echoed twice when switching between the two.

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

const (
	KeyCtrlC = 3
	KeyCtrlD = 4
)

var (
	ErrCancelled = errors.New("cancelled")
	ErrIdle      = errors.New("locked after being idle")
)

type Keyboard struct {
	Chunks      chan []byte
	Pending     []byte
	IdleTimeout time.Duration // Zero waits forever.
}

// NewKeyboard starts reading source in the background. translateReadError
// lets a platform turn a read error into a key instead of the end of input.
func NewKeyboard(source io.Reader, translateReadError func(byteCount int, err error) ([]byte, bool)) *Keyboard {
	keyboard := &Keyboard{Chunks: make(chan []byte, 64)}
	go func() {
		buffer := make([]byte, 4096)
		for {
			byteCount, err := source.Read(buffer)
			if byteCount > 0 {
				keyboard.Chunks <- append([]byte(nil), buffer[:byteCount]...)
			}
			if err == nil {
				continue
			}
			if key, isKey := translateReadError(byteCount, err); isKey {
				keyboard.Chunks <- key
				continue
			}
			close(keyboard.Chunks)
			return
		}
	}()
	return keyboard
}

// Read feeds the line editor. Ctrl+C and Ctrl+D become ErrCancelled here;
// in an SSH session they go to the server like any other key.
func (keyboard *Keyboard) Read(buffer []byte) (int, error) {
	if len(keyboard.Pending) == 0 {
		if err := keyboard.WaitForInput(); err != nil {
			return 0, err
		}
	}
	if IsCancelKey(keyboard.Pending[0]) {
		keyboard.Pending = keyboard.Pending[1:]
		return 0, ErrCancelled
	}
	length := len(keyboard.Pending)
	for index, key := range keyboard.Pending {
		if IsCancelKey(key) {
			length = index
			break
		}
	}
	byteCount := copy(buffer, keyboard.Pending[:length])
	keyboard.Pending = keyboard.Pending[byteCount:]
	return byteCount, nil
}

func IsCancelKey(key byte) bool {
	return key == KeyCtrlC || key == KeyCtrlD
}

func (keyboard *Keyboard) WaitForInput() error {
	var timeout <-chan time.Time
	if keyboard.IdleTimeout > 0 {
		timer := time.NewTimer(keyboard.IdleTimeout)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case chunk, isOpen := <-keyboard.Chunks:
		if !isOpen {
			return io.EOF
		}
		keyboard.Pending = chunk
		return nil
	case <-timeout:
		return ErrIdle
	}
}

// NextInput is used by the SSH session. It returns false once done is closed.
func (keyboard *Keyboard) NextInput(done <-chan struct{}) ([]byte, bool) {
	if len(keyboard.Pending) > 0 {
		input := keyboard.Pending
		keyboard.Pending = nil
		return input, true
	}
	select {
	case chunk, isOpen := <-keyboard.Chunks:
		return chunk, isOpen
	case <-done:
		return nil, false
	}
}

// DiscardTypedAhead stops keys typed before a password prompt from going into the password.
func (keyboard *Keyboard) DiscardTypedAhead() {
	keyboard.Pending = nil
	for {
		select {
		case _, isOpen := <-keyboard.Chunks:
			if !isOpen {
				return
			}
		default:
			return
		}
	}
}

// CommandHistory backs the up arrow. It records commands but not answers to questions.
type CommandHistory struct {
	Entries []string
	Enabled bool
}

const MaximumHistoryEntries = 100

func (history *CommandHistory) Add(entry string) {
	if !history.Enabled || strings.TrimSpace(entry) == "" {
		return
	}
	history.Entries = append(history.Entries, entry)
	if len(history.Entries) > MaximumHistoryEntries {
		history.Entries = history.Entries[1:]
	}
}

func (history *CommandHistory) Len() int {
	return len(history.Entries)
}

func (history *CommandHistory) At(index int) string {
	return history.Entries[len(history.Entries)-1-index]
}

func (history *CommandHistory) Clear() {
	history.Entries = nil
}

type Console struct {
	Keyboard   *Keyboard
	Output     io.Writer
	WindowSize func() (width, height int)
	History    *CommandHistory
	LineEditor *term.Terminal
	OutputLock sync.Mutex
}

type ReaderWriter struct {
	io.Reader
	io.Writer
}

func NewConsole(keyboard *Keyboard, output io.Writer, windowSize func() (int, int)) *Console {
	console := &Console{Keyboard: keyboard, Output: output, WindowSize: windowSize, History: &CommandHistory{}}
	console.ResetLineEditor()
	return console
}

// ResetLineEditor is needed after Ctrl+C or an error, because x/term's
// editor keeps the half-typed line otherwise.
func (console *Console) ResetLineEditor() {
	console.LineEditor = term.NewTerminal(ReaderWriter{console.Keyboard, console.Output}, "")
	console.LineEditor.History = console.History
	console.UpdateLineEditorSize()
}

func (console *Console) UpdateLineEditorSize() {
	if width, height := console.WindowSize(); width > 0 {
		console.LineEditor.SetSize(width, height)
	}
}

// Printf adds the carriage returns a raw-mode console needs at each new line.
func (console *Console) Printf(format string, arguments ...any) {
	console.OutputLock.Lock()
	defer console.OutputLock.Unlock()
	text := fmt.Sprintf(format, arguments...)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n")
	io.WriteString(console.Output, text)
}

func (console *Console) ReadLine(prompt string, addToHistory bool) (string, error) {
	console.UpdateLineEditorSize()
	console.History.Enabled = addToHistory
	console.LineEditor.SetPrompt(prompt)
	line, err := console.LineEditor.ReadLine()
	if err == term.ErrPasteIndicator {
		err = nil
	}
	if err != nil {
		console.EndInterruptedLine(err)
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (console *Console) EndInterruptedLine(err error) {
	if err == ErrCancelled {
		console.Printf("^C\n")
	} else {
		console.Printf("\n")
	}
	console.ResetLineEditor()
}

func (console *Console) ReadCommand(prompt string) (string, error) {
	return console.ReadLine(prompt, true)
}

// Ask returns defaultAnswer when the user just presses Enter.
func (console *Console) Ask(question, defaultAnswer string) (string, error) {
	prompt := question + ": "
	if defaultAnswer != "" {
		prompt = fmt.Sprintf("%s [%s]: ", question, defaultAnswer)
	}
	answer, err := console.ReadLine(prompt, false)
	if answer == "" {
		answer = defaultAnswer
	}
	return answer, err
}

// AskSecret reads without showing what is typed. The caller should Wipe the result.
func (console *Console) AskSecret(prompt string) ([]byte, error) {
	console.UpdateLineEditorSize()
	secret, err := console.LineEditor.ReadPassword(prompt + ": ")
	if err != nil {
		console.EndInterruptedLine(err)
		return nil, err
	}
	return []byte(secret), nil
}

// AskYesNo insists on an answer: Enter alone does nothing.
func (console *Console) AskYesNo(question string) (bool, error) {
	for {
		answer, err := console.ReadLine(question+" (Y/N): ", false)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
	}
}

// AskNewPassword asks twice and enforces a minimum length.
func (console *Console) AskNewPassword(prompt string, minimumLength int) ([]byte, error) {
	for {
		password, err := console.AskSecret(prompt)
		if err != nil {
			return nil, err
		}
		if len([]rune(string(password))) < minimumLength {
			Wipe(password)
			console.Printf("It must be at least %d characters. Several random words make a strong, memorable one.\n", minimumLength)
			continue
		}
		confirmation, err := console.AskSecret("Type it again")
		if err != nil {
			Wipe(password)
			return nil, err
		}
		matches := string(password) == string(confirmation)
		Wipe(confirmation)
		if matches {
			return password, nil
		}
		Wipe(password)
		console.Printf("They didn't match. Try again.\n")
	}
}

func (console *Console) ShowProgress(message string) {
	console.Printf("%s", message)
}

func (console *Console) ClearProgress() {
	console.Printf("\r\x1b[K")
}

func (console *Console) ClearScreenAndScrollback() {
	console.Printf("\x1b[0m\x1b[H\x1b[2J\x1b[3J")
}
