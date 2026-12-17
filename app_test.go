package main

// These tests drive the whole program the way a person would: they type at
// the KYGMSSH> prompt and log in to a real SSH server running in the test.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	TestMasterPassword = "correct horse battery staple"
	TestServerPassword = "server-pw"
	TestOneTimeCode    = "123456"
	ExpectTimeout      = 10 * time.Second
)

// ---------------------------------------------------------------------------
// A scripted user at a fake console

type FakeScreen struct {
	Lock          sync.Mutex
	Text          bytes.Buffer
	MatchedLength int
}

func (screen *FakeScreen) Write(data []byte) (int, error) {
	screen.Lock.Lock()
	defer screen.Lock.Unlock()
	return screen.Text.Write(data)
}

type ScriptedUser struct {
	Test     *testing.T
	Keys     *io.PipeWriter
	Screen   *FakeScreen
	App      *App
	Finished chan error
}

func NewScriptedUser(test *testing.T, vaultPath string) *ScriptedUser {
	keyReader, keyWriter := io.Pipe()
	screen := &FakeScreen{}
	neverTranslate := func(int, error) ([]byte, bool) { return nil, false }
	keyboard := NewKeyboard(keyReader, neverTranslate)
	console := NewConsole(keyboard, screen, func() (int, int) { return 100, 40 })
	return &ScriptedUser{
		Test:     test,
		Keys:     keyWriter,
		Screen:   screen,
		App:      &App{Console: console, VaultPath: vaultPath, ConnectToMachine: Connect},
		Finished: make(chan error, 1),
	}
}

func (user *ScriptedUser) Start(singleCommand string) *ScriptedUser {
	go func() { user.Finished <- user.App.Run(singleCommand) }()
	return user
}

// Expect waits until text appears on screen after the previous match.
func (user *ScriptedUser) Expect(text string) {
	user.Test.Helper()
	deadline := time.Now().Add(ExpectTimeout)
	for time.Now().Before(deadline) {
		if user.TryMatch(text) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	user.Test.Fatalf("never saw %q. Screen after the last match:\n%s", text, user.UnmatchedText())
}

func (user *ScriptedUser) TryMatch(text string) bool {
	screen := user.Screen
	screen.Lock.Lock()
	defer screen.Lock.Unlock()
	position := strings.Index(screen.Text.String()[screen.MatchedLength:], text)
	if position < 0 {
		return false
	}
	screen.MatchedLength += position + len(text)
	return true
}

func (user *ScriptedUser) UnmatchedText() string {
	user.Screen.Lock.Lock()
	defer user.Screen.Lock.Unlock()
	return user.Screen.Text.String()[user.Screen.MatchedLength:]
}

func (user *ScriptedUser) ExpectWithout(text, forbidden string) {
	user.Test.Helper()
	before := user.Screen.MatchedLength
	user.Expect(text)
	user.Screen.Lock.Lock()
	shown := user.Screen.Text.String()[before:user.Screen.MatchedLength]
	user.Screen.Lock.Unlock()
	if strings.Contains(shown, forbidden) {
		user.Test.Fatalf("saw %q before %q:\n%s", forbidden, text, shown)
	}
}

func (user *ScriptedUser) Type(keys string) {
	user.Test.Helper()
	if _, err := user.Keys.Write([]byte(keys)); err != nil {
		user.Test.Fatal(err)
	}
}

func (user *ScriptedUser) Answer(prompt, line string) {
	user.Test.Helper()
	user.Expect(prompt)
	user.Type(line + "\r")
}

func (user *ScriptedUser) Finish() error {
	user.Test.Helper()
	user.Keys.Close()
	select {
	case err := <-user.Finished:
		return err
	case <-time.After(ExpectTimeout):
		user.Test.Fatal("kygmssh did not exit")
		return nil
	}
}

// ---------------------------------------------------------------------------
// A small SSH server with a pretend shell

type TestServer struct {
	Address        string
	Lock           sync.Mutex
	HostKey        ssh.Signer
	Password       string
	AskForCode     bool
	SuccessfulLogs int
}

func NewHostKey(test *testing.T) ssh.Signer {
	_, privateKey, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		test.Fatal(err)
	}
	return signer
}

func StartTestServer(test *testing.T, password string) *TestServer {
	server := &TestServer{HostKey: NewHostKey(test), Password: password}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { listener.Close() })
	server.Address = listener.Addr().String()
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go server.Serve(connection)
		}
	}()
	return server
}

func (server *TestServer) SetHostKey(hostKey ssh.Signer) {
	server.Lock.Lock()
	defer server.Lock.Unlock()
	server.HostKey = hostKey
}

func (server *TestServer) SetAskForCode(askForCode bool) {
	server.Lock.Lock()
	defer server.Lock.Unlock()
	server.AskForCode = askForCode
}

func (server *TestServer) LoginCount() int {
	server.Lock.Lock()
	defer server.Lock.Unlock()
	return server.SuccessfulLogs
}

func (server *TestServer) Config() *ssh.ServerConfig {
	server.Lock.Lock()
	defer server.Lock.Unlock()
	password, askForCode := server.Password, server.AskForCode

	checkCode := func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		answers, err := challenge("", "", []string{"Verification code: "}, []bool{false})
		if err == nil && len(answers) == 1 && answers[0] == TestOneTimeCode {
			return nil, nil
		}
		return nil, errors.New("wrong code")
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, typed []byte) (*ssh.Permissions, error) {
			if string(typed) != password {
				return nil, errors.New("wrong password")
			}
			if askForCode {
				return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: checkCode}}
			}
			return nil, nil
		},
	}
	config.AddHostKey(server.HostKey)
	return config
}

func (server *TestServer) Serve(connection net.Conn) {
	sshConnection, channels, requests, err := ssh.NewServerConn(connection, server.Config())
	if err != nil {
		connection.Close()
		return
	}
	defer sshConnection.Close()
	server.Lock.Lock()
	server.SuccessfulLogs++
	server.Lock.Unlock()

	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			return
		}
		go AcceptSessionRequests(channelRequests)
		RunPretendShell(channel)
	}
}

func AcceptSessionRequests(requests <-chan *ssh.Request) {
	for request := range requests {
		isAccepted := request.Type == "pty-req" || request.Type == "shell" || request.Type == "window-change"
		request.Reply(isAccepted, nil)
	}
}

// RunPretendShell echoes each line back; "exit" ends the session.
func RunPretendShell(channel ssh.Channel) {
	io.WriteString(channel, "remote$ ")
	var line []byte
	buffer := make([]byte, 256)
	for {
		byteCount, err := channel.Read(buffer)
		if err != nil {
			return
		}
		for _, key := range buffer[:byteCount] {
			if key != '\r' {
				line = append(line, key)
				continue
			}
			if string(line) == "exit" {
				channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				channel.Close()
				return
			}
			io.WriteString(channel, "\r\nyou typed: "+string(line)+"\r\nremote$ ")
			line = line[:0]
		}
	}
}

// ---------------------------------------------------------------------------
// Tests

func TestFullSession(test *testing.T) {
	server := StartTestServer(test, TestServerPassword)
	folder := test.TempDir()
	vaultPath := filepath.Join(folder, VaultFileName)
	user := NewScriptedUser(test, vaultPath).Start("")

	// First run: too short, then a mismatch, then right.
	user.Answer("New master password: ", "short")
	user.Expect("at least 12 characters")
	user.Answer("New master password: ", TestMasterPassword)
	user.Answer("Type it again: ", TestMasterPassword+"x")
	user.Expect("didn't match")
	user.Answer("New master password: ", TestMasterPassword)
	user.Answer("Type it again: ", TestMasterPassword)
	user.Expect("Created")

	// Add a machine, giving the address as host:port.
	user.Answer("KYGMSSH> ", "add")
	user.Answer("Name", "12")
	user.Expect("only a number")
	user.Answer("Name", "web01")
	user.Answer("Address", server.Address)
	user.Answer("User name", "admin")
	user.Answer("Password (or just Enter", "")
	user.Expect("Added web01")

	// Ctrl+C cancels a question, and the prompt still works afterwards.
	user.Answer("KYGMSSH> ", "add")
	user.Expect("Name")
	user.Type("half-typ\x03")
	user.Expect("Cancelled.")

	// Short command names work; ambiguous ones are explained.
	user.Answer("KYGMSSH> ", "e web01")
	user.Expect("could mean edit or export or exit")
	user.Answer("KYGMSSH> ", "li")
	user.Expect("web01")
	user.Expect("not saved")

	// First login: approve the identity, mistype the password once, then save it.
	user.Answer("KYGMSSH> ", "con web01")
	user.Expect("first login to web01")
	user.Expect(ssh.FingerprintSHA256(server.HostKey.PublicKey()))
	user.Answer("Trust this server (Y/N): ", "y")
	user.Answer("Password for admin@", "wrong")
	user.Expect("asking for the password again")
	user.Answer("Password for admin@", TestServerPassword)
	user.Answer("Save this password for web01 (Y/N): ", "y")
	user.Expect("Saved.")
	user.Answer("remote$ ", "hello there")
	user.Expect("you typed: hello there")
	user.Answer("remote$ ", "exit")
	user.Expect("Disconnected from web01.")

	// Second login by number: nothing to approve or type.
	user.Answer("KYGMSSH> ", "connect 1")
	user.ExpectWithout("remote$ ", "Password for")
	user.Type("exit\r")
	user.Expect("Disconnected from web01.")

	// The server's identity changes: blocked before any password is sent.
	loginsBefore := server.LoginCount()
	server.SetHostKey(NewHostKey(test))
	user.Answer("KYGMSSH> ", "connect web01")
	user.Expect("WARNING: web01 is NOT presenting the identity")
	if server.LoginCount() != loginsBefore {
		test.Fatal("a login happened with a changed server identity")
	}
	user.Answer("KYGMSSH> ", "forget identity web01")
	user.Expect("Forgot web01's identity")
	user.Answer("KYGMSSH> ", "connect web01")
	user.Answer("Trust this server (Y/N): ", "y")
	user.Answer("remote$ ", "exit")
	user.Expect("Disconnected")

	// The server now wants a one-time code after the password.
	server.SetAskForCode(true)
	user.Answer("KYGMSSH> ", "connect web01")
	user.Answer("Verification code: ", TestOneTimeCode)
	user.Answer("remote$ ", "exit")
	user.Expect("Disconnected")

	// Show, reveal, export, remove, import.
	user.Answer("KYGMSSH> ", "show web01")
	user.Expect("Identity:  ssh-ed25519 SHA256:")
	user.Answer("KYGMSSH> ", "show pass web01")
	user.Expect("Password for web01: " + TestServerPassword)
	exportPath := filepath.Join(folder, "backup.vault")
	user.Answer("KYGMSSH> ", "export "+exportPath)
	user.Answer("Protect the copy with your current master password (Y/N): ", "y")
	user.Expect("Exported 1 machine")
	user.Answer("KYGMSSH> ", "remove web01")
	user.Answer("can't be undone (Y/N): ", "y")
	user.Expect("Removed web01")
	user.Answer("KYGMSSH> ", "import "+exportPath)
	user.Expect("Imported: 1 added")

	// Change the master password.
	user.Answer("KYGMSSH> ", "change password")
	user.Answer("Current master password: ", "not it at all")
	user.Expect("isn't the current master password")
	user.Answer("KYGMSSH> ", "change password")
	user.Answer("Current master password: ", TestMasterPassword)
	user.Answer("New master password: ", "a brand new passphrase")
	user.Answer("Type it again: ", "a brand new passphrase")
	user.Expect("Master password changed")
	user.Answer("KYGMSSH> ", "exit")
	if err := user.Finish(); err != nil {
		test.Fatal(err)
	}

	// Reopen: the old password fails, the new one works.
	nextRun := NewScriptedUser(test, vaultPath).Start("list")
	nextRun.Answer("Master password: ", TestMasterPassword)
	nextRun.Expect("Wrong password")
	nextRun.Answer("Master password: ", "a brand new passphrase")
	nextRun.Expect("web01")
	if err := nextRun.Finish(); err != nil {
		test.Fatal(err)
	}

	file, _ := os.ReadFile(vaultPath)
	if bytes.Contains(file, []byte(TestServerPassword)) || bytes.Contains(file, []byte("web01")) {
		test.Fatal("plain text found in the vault file")
	}
}

func TestLocksWhenIdle(test *testing.T) {
	originalIdleLock := IdleLockAfter
	IdleLockAfter = 300 * time.Millisecond
	defer func() { IdleLockAfter = originalIdleLock }()

	user := NewScriptedUser(test, filepath.Join(test.TempDir(), VaultFileName)).Start("")
	user.Answer("New master password: ", TestMasterPassword)
	user.Answer("Type it again: ", TestMasterPassword)
	user.Expect("KYGMSSH> ")
	user.Expect("Locked after")
	user.Answer("Master password: ", TestMasterPassword)
	user.Answer("KYGMSSH> ", "list")
	user.Expect("No machines yet")
	user.Type("exit\r")
	if err := user.Finish(); err != nil {
		test.Fatal(err)
	}
}

func TestSaveConflictIsReported(test *testing.T) {
	vaultPath := filepath.Join(test.TempDir(), VaultFileName)
	if _, err := CreateVault(vaultPath, []byte(TestMasterPassword)); err != nil {
		test.Fatal(err)
	}
	user := NewScriptedUser(test, vaultPath).Start("")
	user.Answer("Master password: ", TestMasterPassword)
	user.Expect("KYGMSSH> ")

	otherCopy, _ := OpenVault(vaultPath, []byte(TestMasterPassword))
	otherCopy.Update(func(machines []Machine) ([]Machine, error) {
		return append(machines, Machine{Name: "other", Address: "other", Port: 22, User: "user"}), nil
	})

	user.Type("add nas\r")
	user.Answer("Address", "nas.local")
	user.Answer("Port", "")
	user.Answer("User name", "root")
	user.Answer("Password (or just Enter", "")
	user.Expect("Another copy of kygmssh changed the vault")
	user.Type("exit\r")
	user.Finish()
}
