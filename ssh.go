package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	DialTimeout          = 15 * time.Second
	NetworkTimeout       = 30 * time.Second
	KeepAliveInterval    = 30 * time.Second
	MaximumTypedAttempts = 3
)

// Certificates are left out on purpose: they change whenever they are
// re-issued, which would look like an attack every time.
var PreferredHostKeyAlgorithms = []string{
	ssh.KeyAlgoED25519,
	ssh.KeyAlgoECDSA256,
	ssh.KeyAlgoECDSA384,
	ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512,
	ssh.KeyAlgoRSASHA256,
}

// Once a server's identity is approved, only that type of identity is accepted from it.
var AlgorithmsForHostKeyType = map[string][]string{
	ssh.KeyAlgoED25519:  {ssh.KeyAlgoED25519},
	ssh.KeyAlgoECDSA256: {ssh.KeyAlgoECDSA256},
	ssh.KeyAlgoECDSA384: {ssh.KeyAlgoECDSA384},
	ssh.KeyAlgoECDSA521: {ssh.KeyAlgoECDSA521},
	ssh.KeyAlgoRSA:      {ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
}

var ErrIdentityChanged = errors.New("identity changed")

type LoginResult struct {
	Client           *ssh.Client
	Password         string
	PasswordWasTyped bool
	ApprovedHostKey  string // Set when the user approved a new server identity during this login.
}

// LoginAttempt holds the state of one login while x/crypto/ssh calls back into it.
type LoginAttempt struct {
	Console            *Console
	Machine            Machine
	Connection         net.Conn
	Result             *LoginResult
	StopReason         error // Why one of our callbacks stopped the login, if it did.
	TriedSavedPassword bool
	TypedAttempts      int
}

// Connect never sends a password before the server has proved it is the
// machine approved earlier, or the user has approved it now.
func Connect(console *Console, machine Machine) (*LoginResult, error) {
	connection, err := net.DialTimeout("tcp", machine.HostAndPort(true), DialTimeout)
	if err != nil {
		return nil, fmt.Errorf("could not reach %s: %s", machine.HostAndPort(true), DescribeNetworkError(err))
	}
	attempt := &LoginAttempt{Console: console, Machine: machine, Connection: connection, Result: &LoginResult{}}
	attempt.ResumeNetworkTimeout()

	sshConnection, channels, requests, err := ssh.NewClientConn(connection, machine.HostAndPort(true), attempt.ClientConfig())
	if err != nil {
		connection.Close()
		return attempt.Result, attempt.ExplainFailure(err)
	}
	connection.SetDeadline(time.Time{})
	attempt.Result.Client = ssh.NewClient(sshConnection, channels, requests)
	go KeepConnectionAlive(attempt.Result.Client)
	return attempt.Result, nil
}

func (attempt *LoginAttempt) ClientConfig() *ssh.ClientConfig {
	config := &ssh.ClientConfig{
		User:              attempt.Machine.User,
		HostKeyAlgorithms: PreferredHostKeyAlgorithms,
		HostKeyCallback:   attempt.VerifyHostKey,
		BannerCallback:    attempt.ShowBanner,
		Timeout:           DialTimeout,
		Auth: []ssh.AuthMethod{
			ssh.RetryableAuthMethod(ssh.PasswordCallback(attempt.NextPassword), MaximumTypedAttempts+1),
			ssh.RetryableAuthMethod(ssh.KeyboardInteractive(attempt.AnswerServerQuestions), MaximumTypedAttempts+1),
		},
	}
	if savedKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(attempt.Machine.HostKey)); err == nil {
		if algorithms, isKnown := AlgorithmsForHostKeyType[savedKey.Type()]; isKnown {
			config.HostKeyAlgorithms = algorithms
		}
	}
	return config
}

// The network deadline guards against a server that stops answering.
// It is paused while waiting for the user to type.

func (attempt *LoginAttempt) PauseNetworkTimeout() {
	attempt.Connection.SetDeadline(time.Time{})
}

func (attempt *LoginAttempt) ResumeNetworkTimeout() {
	attempt.Connection.SetDeadline(time.Now().Add(NetworkTimeout))
}

func (attempt *LoginAttempt) Stop(reason error) error {
	attempt.StopReason = reason
	return reason
}

func (attempt *LoginAttempt) ShowBanner(message string) error {
	attempt.Console.Printf("%s", RemoveControlCharacters(message))
	if !strings.HasSuffix(message, "\n") {
		attempt.Console.Printf("\n")
	}
	return nil
}

func (attempt *LoginAttempt) VerifyHostKey(_ string, _ net.Addr, key ssh.PublicKey) error {
	presentedKey := string(bytes.TrimSpace(ssh.MarshalAuthorizedKey(key)))
	if attempt.Machine.HostKey == "" {
		return attempt.AskToTrustHostKey(key, presentedKey)
	}
	if presentedKey != attempt.Machine.HostKey {
		return attempt.Stop(ErrIdentityChanged)
	}
	return nil
}

func (attempt *LoginAttempt) AskToTrustHostKey(key ssh.PublicKey, presentedKey string) error {
	attempt.PauseNetworkTimeout()
	defer attempt.ResumeNetworkTimeout()

	console := attempt.Console
	console.Printf("\nThis is the first login to %s. Its identity is:\n", attempt.Machine.Name)
	console.Printf("  %s %s\n", key.Type(), ssh.FingerprintSHA256(key))
	console.Printf("If you can, check this matches the server (run: ssh-keygen -lf /etc/ssh/%s).\n", HostKeyFileName(key.Type()))
	trusted, err := console.AskYesNo("Trust this server")
	if err != nil {
		return attempt.Stop(err)
	}
	if !trusted {
		return attempt.Stop(errors.New("you chose not to trust the server, so no password was sent"))
	}
	attempt.Result.ApprovedHostKey = presentedKey
	return nil
}

func HostKeyFileName(keyType string) string {
	switch {
	case strings.Contains(keyType, "ed25519"):
		return "ssh_host_ed25519_key.pub"
	case strings.Contains(keyType, "ecdsa"):
		return "ssh_host_ecdsa_key.pub"
	}
	return "ssh_host_rsa_key.pub"
}

// NextPassword gives the saved password first, then asks, up to
// MaximumTypedAttempts times across both ways a server can ask for one.
func (attempt *LoginAttempt) NextPassword() (string, error) {
	machine := attempt.Machine
	if machine.Password != "" && !attempt.TriedSavedPassword {
		attempt.TriedSavedPassword = true
		attempt.Result.Password, attempt.Result.PasswordWasTyped = machine.Password, false
		return machine.Password, nil
	}
	if attempt.TypedAttempts >= MaximumTypedAttempts {
		return "", attempt.Stop(fmt.Errorf("the server refused the password %d times", MaximumTypedAttempts))
	}
	if attempt.TriedSavedPassword || attempt.TypedAttempts > 0 {
		attempt.Console.Printf("The server is asking for the password again.\n")
	}
	attempt.TypedAttempts++

	attempt.PauseNetworkTimeout()
	defer attempt.ResumeNetworkTimeout()
	attempt.Console.Keyboard.DiscardTypedAhead()
	typed, err := attempt.Console.AskSecret("Password for " + machine.Target())
	if err != nil {
		return "", attempt.Stop(err)
	}
	attempt.Result.Password, attempt.Result.PasswordWasTyped = string(typed), true
	Wipe(typed)
	return attempt.Result.Password, nil
}

// AnswerServerQuestions handles "keyboard-interactive" logins. A single plain
// password question is answered like any password; everything else, such as
// one-time codes, is shown to the user to answer.
func (attempt *LoginAttempt) AnswerServerQuestions(name, instruction string, questions []string, showAnswers []bool) ([]string, error) {
	if len(questions) == 1 && !showAnswers[0] && LooksLikePasswordQuestion(questions[0]) {
		password, err := attempt.NextPassword()
		return []string{password}, err
	}

	attempt.PauseNetworkTimeout()
	defer attempt.ResumeNetworkTimeout()
	console := attempt.Console
	if heading := strings.TrimSpace(RemoveControlCharacters(name + "\n" + instruction)); heading != "" {
		console.Printf("%s\n", heading)
	}
	answers := make([]string, len(questions))
	for index, question := range questions {
		question = strings.TrimSuffix(strings.TrimSpace(RemoveControlCharacters(question)), ":")
		answer, err := attempt.AskServerQuestion(question, showAnswers[index])
		if err != nil {
			return nil, attempt.Stop(err)
		}
		answers[index] = answer
	}
	return answers, nil
}

func (attempt *LoginAttempt) AskServerQuestion(question string, showAnswer bool) (string, error) {
	if showAnswer {
		return attempt.Console.Ask(question, "")
	}
	secret, err := attempt.Console.AskSecret(question)
	defer Wipe(secret)
	return string(secret), err
}

func LooksLikePasswordQuestion(question string) bool {
	question = strings.ToLower(question)
	if !strings.Contains(question, "password") {
		return false
	}
	otherKindsOfQuestion := []string{"one-time", "otp", "token", "code", "verification", "new", "current", "old", "retype", "expired", "change", "again"}
	for _, word := range otherKindsOfQuestion {
		if strings.Contains(question, word) {
			return false
		}
	}
	return true
}

func (attempt *LoginAttempt) ExplainFailure(err error) error {
	machineName := attempt.Machine.Name
	message := err.Error()
	passwordWasAsked := attempt.TriedSavedPassword || attempt.TypedAttempts > 0
	switch {
	case attempt.StopReason != nil:
		return attempt.StopReason
	case strings.Contains(message, "no common algorithm for host key"):
		return fmt.Errorf("%s no longer offers the identity type you approved, which can mean it is not the same server. If it was reinstalled, use: forget identity %s", machineName, machineName)
	case strings.Contains(message, "unable to authenticate") && !passwordWasAsked:
		return fmt.Errorf("%s doesn't accept password logins", machineName)
	case strings.Contains(message, "unable to authenticate"):
		return errors.New("the server refused the login")
	}
	return fmt.Errorf("connection to %s failed: %s", machineName, DescribeNetworkError(err))
}

func DescribeNetworkError(err error) string {
	var operationError *net.OpError
	if errors.As(err, &operationError) && operationError.Err != nil {
		err = operationError.Err
	}
	message := err.Error()
	if errors.Is(err, os.ErrDeadlineExceeded) || strings.Contains(message, "timeout") {
		return "it did not answer in time"
	}
	return strings.TrimPrefix(message, "ssh: ")
}

// KeepConnectionAlive closes the connection if the server stops answering,
// so a dead network never leaves you stuck in a frozen session.
func KeepConnectionAlive(client *ssh.Client) {
	for {
		time.Sleep(KeepAliveInterval)
		answered := make(chan error, 1)
		go func() {
			_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
			answered <- err
		}()
		select {
		case err := <-answered:
			if err != nil {
				return // The connection is already closed.
			}
		case <-time.After(KeepAliveInterval):
			client.Close()
			return
		}
	}
}

// TerminalReset undoes anything a remote program left switched on:
// colours, a hidden cursor, mouse tracking, bracketed paste, keypad modes.
const TerminalReset = "\x1b[0m\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?1l\x1b>"

func RunShell(console *Console, client *ssh.Client) error {
	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("could not start a session: %w", err)
	}
	defer session.Close()

	width, height := RequestedTerminalSize(console)
	if err := session.RequestPty(TerminalType(), height, width, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return fmt.Errorf("the server refused a terminal: %w", err)
	}
	serverInput, err := session.StdinPipe()
	if err != nil {
		return err
	}
	output := LockedWriter{Writer: console.Output}
	session.Stdout, session.Stderr = &output, &output
	if err := session.Shell(); err != nil {
		return fmt.Errorf("could not start the shell: %w", err)
	}

	done := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(2)
	go ForwardKeyboard(console.Keyboard, serverInput, done, &workers)
	go ForwardWindowResizes(console, session, width, height, done, &workers)

	err = session.Wait()
	close(done)
	session.Close()
	workers.Wait()
	console.Printf("%s\n", TerminalReset)

	var exitError *ssh.ExitError
	remoteShellExitedNormally := err == nil || errors.As(err, &exitError)
	if !remoteShellExitedNormally {
		return errors.New("the connection was lost")
	}
	return nil
}

func TerminalType() string {
	terminalType := os.Getenv("TERM")
	if terminalType == "" || terminalType == "dumb" {
		return "xterm-256color"
	}
	return terminalType
}

func RequestedTerminalSize(console *Console) (width, height int) {
	width, height = console.WindowSize()
	if width <= 0 {
		return 80, 24
	}
	return width, height
}

func ForwardKeyboard(keyboard *Keyboard, serverInput io.WriteCloser, done <-chan struct{}, workers *sync.WaitGroup) {
	defer workers.Done()
	for {
		input, isOpen := keyboard.NextInput(done)
		if !isOpen {
			serverInput.Close()
			return
		}
		if _, err := serverInput.Write(input); err != nil {
			return
		}
	}
}

func ForwardWindowResizes(console *Console, session *ssh.Session, width, height int, done <-chan struct{}, workers *sync.WaitGroup) {
	defer workers.Done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			newWidth, newHeight := console.WindowSize()
			if newWidth > 0 && (newWidth != width || newHeight != height) {
				width, height = newWidth, newHeight
				session.WindowChange(height, width)
			}
		}
	}
}

// LockedWriter stops the server's output and error streams writing over each other.
type LockedWriter struct {
	Writer io.Writer
	Lock   sync.Mutex
}

func (writer *LockedWriter) Write(data []byte) (int, error) {
	writer.Lock.Lock()
	defer writer.Lock.Unlock()
	return writer.Writer.Write(data)
}
