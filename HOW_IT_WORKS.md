# How kygmssh works

A guided tour of the code: where execution starts, where it goes next, and what every file does.
Links jump to the line in VSCodium (Ctrl+click in the editor, or click in the Markdown preview).

## Go in 60 seconds, for .NET developers

| Go | Closest .NET idea |
|---|---|
| `package main` + `func main()` | `Program.cs` with `static void Main()` |
| All `.go` files in a folder are one package | One assembly made of many partial files |
| `func init()` | A static constructor: runs once, before `main` |
| `func (vault *Vault) Save()` | An instance method on `Vault`; `vault` is `this` |
| `defer cleanup()` | A `finally` block, declared where the resource is opened |
| `go DoWork()` | `Task.Run(DoWork)` |
| `chan []byte` | A thread-safe queue, like `Channel<byte[]>` |
| Returning `error` | Exceptions, but returned and checked by hand |
| A file named `*_windows.go` or `*_linux.go` | `#if WINDOWS`: only built for that system |
| `go.mod` | The `.csproj` package references |

There is no dependency injection, reflection or framework. Every call is a plain function call you can
follow with "Go to Definition" (F12).

## The big picture

```
main.go          startup: set up the console, find the vault, hand over to the App
   │
   ▼
commands.go      the App: unlock, then the KYGMSSH> prompt loop and every command
   │
   ├──► console.go    keyboard input and questions (used by everything that talks to the user)
   ├──► vault.go      encryption and saving (used whenever the machine list is read or changed)
   ├──► machine.go    checking typed values and finding machines by name or number
   └──► ssh.go        logging in to a machine and running the remote session
              │
              ▼
         platform_windows.go / platform_linux.go   the few system-specific calls
```

The rule that keeps this simple: **only `commands.go` decides what happens next.** The other files are
tools it calls; they never call back into `commands.go`.

---

## 1. Startup

**Entry point: [main.go → main](main.go#L22)**

Before `main` runs, Go runs [commands.go → init](commands.go#L52), which fills
`AllCommands`, the table of every command.

`main` calls [RunProgram](main.go#L26), which does this, in order:

1. **`help` or `version`?** Print the text and stop. Nothing else is set up.
2. **Is this a real console?** If input or output is redirected to a file or pipe, it refuses to run.
   This protects passwords from ending up in files.
3. **[ProtectProcessMemory](platform_linux.go#L37):** on Linux, blocks other programs from reading
   kygmssh's memory. It does nothing on Windows.
4. **[EnableEscapeCodeOutput](platform_windows.go#L14):** on Windows, lets the console show colours and cursor
   movement from remote programs.
5. **`term.MakeRaw`:** puts the console in raw mode. Each keystroke reaches kygmssh straight away, with
   nothing echoed or line-buffered by the system. `defer restoreConsole()` puts it back when
   `RunProgram` returns, whatever the reason.
6. **[RestoreConsoleWhenStopped](main.go#L85):** also puts the console back if the process is killed.
7. **[NewKeyboard](console.go#L37):** starts the one background reader for all keyboard input
   (see [The keyboard](#the-keyboard)).
8. **[NewConsole](console.go#L181):** wraps the keyboard and screen in the `Console` object
   everything else uses to talk to the user.
9. **[FindVault](main.go#L114):** decides which vault file to use. A `kygmssh.vault` next to the
   program wins; otherwise it's `.kygmssh\kygmssh.vault` in your user folder.
10. **Build the [App](commands.go#L28)** and call [App.Run](commands.go#L133).

`App` holds two functions as fields, `ConnectToMachine` and `ChooseNewVaultLocation`. `main.go` passes in
the real ones and the tests pass in their own, which is the same idea as injecting an interface.

## 2. Unlocking (or creating) the vault

**[App.Run](commands.go#L133) → [App.Unlock](commands.go#L201)**

```
Unlock
 ├─ no vault file yet ──► CreateNewVault
 │                          ├─ ChooseVaultLocation        "1 user folder / 2 next to program"   (main.go)
 │                          ├─ Console.AskNewPassword     asks twice, 12 characters minimum     (console.go)
 │                          └─ CreateVault                                                       (vault.go)
 │                               ├─ NewVaultHeader        random salt
 │                               ├─ DeriveKey             Argon2id: password ──► 256-bit key
 │                               └─ Vault.Save            writes the empty, encrypted list
 │
 └─ vault exists ──► Console.AskSecret "Master password"
                     └─ OpenVault                                                                (vault.go)
                          ├─ ReadVaultFile          refuses files over 64 MiB
                          ├─ DecodeHeader           reads the readable first 57 bytes, rejects bad settings
                          ├─ DeriveKey              Argon2id again, with the salt from the file
                          └─ DecryptMachineList
                               ├─ Decrypt           XChaCha20-Poly1305; any change to the file fails here
                               └─ Machine.Validate  every entry checked                         (machine.go)
```

A wrong password and a damaged file both fail in `Decrypt`, and both give `ErrWrongPasswordOrDamaged`.
There is deliberately no way to tell them apart. The password is wiped from memory with
[Wipe](vault.go#L131) as soon as the key is made.

After unlocking, the decrypted list is in `App.Vault.Machines` and the key is in `App.Vault.Key`.
The idle timer is switched on.

## 3. The prompt loop

**[App.Run](commands.go#L133)** loops forever:

```
Console.ReadCommand("KYGMSSH> ")          wait for a line (with editing and up-arrow history)
   │
   ▼
App.ExecuteAndReport(line)
   └─ App.Execute
        ├─ FindCommand("con")             exact name or unambiguous start ──► "connect"
        └─ command.Run(app, arguments)    calls the method listed in AllCommands
   │
   ▼
the error decides what happens next:
   nil            ──► next prompt
   ErrCancelled   ──► "Cancelled." then next prompt                          (Ctrl+C during a question)
   ErrIdle        ──► lock, ask for the master password again
   ErrExit        ──► leave the loop
   anything else  ──► print it as a sentence, then next prompt
```

`kygmssh connect web01` on the command line skips the loop: `Run` calls `Execute` once and returns.

## 4. Commands that change data

Every command lives in [commands.go](commands.go#L422), from `ShowHelp` onwards. They all follow the
same shape. Here is `add`:

```
AddMachine                                                                 (commands.go)
 ├─ AskUntilValid("Name")        ask, check with ValidateNewName, repeat until valid
 ├─ AskAddressAndPort            accepts "host" or "host:port"; SplitAddress (machine.go)
 ├─ AskUntilValid("User name")   checked with ValidateUser (machine.go)
 ├─ AskMachinePassword           hidden input; Enter alone means "don't save one"
 └─ Vault.Update(change)                                                   (vault.go)
      ├─ copies the list and applies the change to the copy
      └─ Vault.Save(copy)
           ├─ EncryptMachineList     sort, turn into JSON, Encrypt with a new random nonce
           ├─ LockFile               OS lock, so two kygmssh windows can't save at once   (platform_*.go)
           ├─ BackUpCurrentFile      refuses if another window changed the file; keeps kygmssh.vault.bak
           ├─ WriteFileAtomically    temp file ──► flush to disk ──► rename over the vault
           └─ only now: Vault.Machines = copy
```

Because the in-memory list only changes after the file is safely written, a failed save changes
nothing anywhere. `edit`, `remove`, `forget identity` and `import` all go through `Vault.Update` the
same way. `change password` uses [Vault.ChangePassword](vault.go#L286), which also re-encrypts the backup.

## 5. Connecting to a machine

**[ConnectToNamedMachine](commands.go#L481)**, the busiest flow:

```
ConnectToNamedMachine                                                      (commands.go)
 ├─ PickMachine                       name or list number ──► FindMachine (machine.go)
 ├─ App.ConnectToMachine = Connect                                         (ssh.go)
 │    ├─ net.DialTimeout              open the network connection (15 s limit)
 │    └─ ssh.NewClientConn            the SSH library runs the login and calls back into LoginAttempt:
 │         ├─ VerifyHostKey           1. "Is this the server I approved before?"
 │         │    ├─ first time ──► AskToTrustHostKey   show fingerprint, ask Y/N
 │         │    └─ different  ──► stop with ErrIdentityChanged   (no password has been sent)
 │         ├─ ShowBanner              any welcome text, with control characters removed
 │         ├─ NextPassword            2. saved password first, then ask (3 tries)
 │         └─ AnswerServerQuestions   3. one-time codes etc., shown to you to answer
 │    ──► returns a LoginResult (the connection, which password worked, any newly approved identity)
 │
 ├─ SaveApprovedHostKey               remember the server's identity
 ├─ WarnIdentityChanged               (only if blocked) the big warning
 ├─ OfferToSavePassword               only if you typed a password and the login worked
 └─ RunShell                                                               (ssh.go)
      ├─ RequestPty + Shell           ask the server for a terminal and a shell
      ├─ go ForwardKeyboard           keys ──► server (Ctrl+C, Ctrl+Z go to the server here)
      ├─ go ForwardWindowResizes      checks the window size twice a second
      ├─ session.Wait                 until you type exit, or the connection drops
      └─ TerminalReset                undo colours/cursor/mouse modes the remote program left on
```

While connected, [KeepConnectionAlive](ssh.go#L279) runs in the background. If the server stops
answering for about a minute, it closes the connection so you're never stuck.

The order inside `ssh.NewClientConn` is the main security property: **the identity check always
happens before any password callback**. The SSH protocol guarantees that order, and `TestFullSession`
checks it.

## 6. Locking

Three ways in, one way out:

```
lock command                 ──► LockNow        ─┐
10 idle minutes at a prompt  ──► LockAfterIdle  ─┼──► LockAndUnlockAgain
                                                 │      ├─ Vault.Lock          wipe the key, drop the list
                                                 │      ├─ History.Clear       forget typed commands
                                                 │      ├─ ClearScreenAndScrollback
                                                 │      └─ Unlock              back to step 2
exit / Ctrl+C at the prompt  ──► Run returns ─────────► LockVaultIfOpen (deferred) ──► console restored ──► process ends
```

The idle timer lives in the keyboard: [Keyboard.WaitForInput](console.go#L88) returns `ErrIdle` if
no key arrives in time. The error passes up through whatever question was waiting, back to the loop.

## The keyboard

This is the least obvious part of the design. **[console.go](console.go)** explains it at the top, in short:

- **One goroutine reads the keyboard**, started in [NewKeyboard](console.go#L37), and puts every chunk of
  keys into the `Chunks` queue.
- **At a prompt,** x/term's line editor reads from that queue through [Keyboard.Read](console.go#L62).
  It handles arrow keys, history, backspace and hidden password entry. Ctrl+C and Ctrl+D become `ErrCancelled`.
- **In an SSH session,** [ForwardKeyboard](ssh.go#L360) reads from the same queue through
  [Keyboard.NextInput](console.go#L108) and sends everything, Ctrl+C included, to the server.

Because there is only ever one reader, no keystroke is lost or doubled when switching between a
prompt and a session. Windows reports Ctrl+Z as "end of input", so
[TranslateConsoleReadError](platform_windows.go#L30) turns it back into a key.

## Errors

Functions return errors upward; only `commands.go` shows them to the user. Some errors are named
values that the code checks for:

| Error | Defined in | Means |
|---|---|---|
| `ErrWrongPasswordOrDamaged` | [vault.go](vault.go#L49) | Decryption failed |
| `ErrNotAVault` | [vault.go](vault.go#L49) | The file isn't a kygmssh vault |
| `ErrChangedElsewhere` | [vault.go](vault.go#L49) | Another kygmssh window saved first |
| `ErrCancelled` | [console.go](console.go#L24) | Ctrl+C or Ctrl+D during a question |
| `ErrIdle` | [console.go](console.go#L24) | No key for 10 minutes |
| `ErrIdentityChanged` | [ssh.go](ssh.go#L44) | The server's identity doesn't match |
| `ErrExit` | [commands.go](commands.go#L26) | The `exit` command |

Error text starts lowercase, as Go convention recommends. [ToSentence](commands.go#L109) capitalises it for display.

## Every file

### The program

| File | What it does | Main parts |
|---|---|---|
| [main.go](main.go) | Startup: console set-up, finding the vault, the `kygmssh help` text | `RunProgram`, `FindVault`, `ChooseVaultLocation` |
| [commands.go](commands.go) | The `App`: unlocking, locking, the prompt loop and every command. The only file that decides what happens next | `App`, `AllCommands`, `Run`, one method per command |
| [console.go](console.go) | Keyboard input and every kind of question: line, yes/no, hidden password, new password | `Keyboard`, `Console`, `CommandHistory` |
| [vault.go](vault.go) | Everything to do with encryption and the vault file. Its top comment shows the file layout byte by byte | `DeriveKey`, `Encrypt`, `Decrypt`, `Vault`, `Save`, `WriteFileAtomically` |
| [machine.go](machine.go) | Checking names, addresses, ports and users; finding a machine by name or number; cleaning text from servers | `ValidateName`, `SplitAddress`, `FindMachine`, `RemoveControlCharacters` |
| [ssh.go](ssh.go) | Logging in (identity check, passwords, one-time codes) and running the remote session | `Connect`, `LoginAttempt`, `RunShell` |
| [platform_windows.go](platform_windows.go) | Windows only: escape-code output, Ctrl+Z handling, file locking | `EnableEscapeCodeOutput`, `LockFile` |
| [platform_linux.go](platform_linux.go) | Linux only: the same functions, plus blocking memory reading | `LockFile`, `ProtectProcessMemory` |

### Tests

| File | What it tests |
|---|---|
| [vault_test.go](vault_test.go) | Encryption and saving: wrong passwords, every single-byte change detected, backups, conflicts, password change, export/import, input checks |
| [app_test.go](app_test.go) | The whole program as a user sees it. A scripted user types at a fake console, and a real SSH server runs inside the test. Covers first run, add, login, identity change, one-time codes, export/import and idle lock |
| [installer/installer_test.go](installer/installer_test.go) | Adding to and removing from PATH, and cleaning Linux startup files |

`vault_test.go` lowers the Argon2 settings in its `init` so the tests run in seconds. That change
only exists in test builds.

### The installer

A separate small program, run with `go run ./installer`.

```
installer/main.go → Run
 ├─ install
 │    ├─ CheckRunningFromSourceFolder   go.mod must say "module kygmssh"
 │    ├─ InstallFolder                  Windows: %LOCALAPPDATA%\Programs\kygmssh   Linux: ~/.local/bin
 │    ├─ BuildProgram                   runs "go build" into that folder
 │    └─ AddFolderToPath
 │         ├─ Windows: ChangeUserPath   edits your PATH in the registry, then AnnounceEnvironmentChange
 │         └─ Linux:   adds one marked line to .bashrc / .zshrc / .profile (if not already on PATH)
 └─ uninstall
      ├─ removes the program file (never the vault)
      └─ RemoveFolderFromPath           undoes the PATH change
```

| File | What it does |
|---|---|
| [installer/main.go](installer/main.go) | The install and uninstall steps, and building |
| [installer/path_windows.go](installer/path_windows.go) | Windows: install folder, PATH in the registry |
| [installer/path_linux.go](installer/path_linux.go) | Linux: install folder, PATH in shell startup files |
| [installer/pathlist.go](installer/pathlist.go) | Adding to and removing from a PATH string (shared, tested) |
| [installer/shellprofile.go](installer/shellprofile.go) | Removing the installer's line from a startup file (shared, tested) |

### Everything else

| File | What it is |
|---|---|
| [go.mod](go.mod), go.sum | The module name, Go version and the three `golang.org/x` libraries; `go.sum` holds their checksums |
| [build-windows.ps1](build-windows.ps1), [build-linux.sh](build-linux.sh) | Check formatting, vet, test, then build into `dist` |
| [README.md](README.md) | Installing and using kygmssh, and the security design |
| [CODING_STANDARDS.md](CODING_STANDARDS.md) | Naming, comments and formatting rules |
| HOW_IT_WORKS.md | This file |
| [.vscode/](.vscode/settings.json) | Editor settings: format on save, F5 to debug, the Go extension |
| [.editorconfig](.editorconfig), [.gitignore](.gitignore), [.gitattributes](.gitattributes) | Formatting for non-Go files; what git ignores (build output, vaults); line endings in git |
| [LICENSE](LICENSE) | The GNU GPL v3 |
| `dist/` | Built programs (not in git) |

## Suggested reading order

For a security review, read in this order. Each step only depends on the ones before it.

1. **[vault.go](vault.go):** the file layout comment, then `DeriveKey`, `Encrypt`, `Decrypt` and `Save`.
   This is the part that protects your data at rest.
2. **[vault_test.go](vault_test.go):** the claims vault.go makes, checked.
3. **[ssh.go](ssh.go):** `Connect`, then `VerifyHostKey` and `NextPassword`.
   This is the part that protects your passwords on the network.
4. **[commands.go](commands.go):** `Run`, then `ConnectToNamedMachine`. This is how the pieces are used.
5. **[console.go](console.go):** only if you want the keyboard details.

To watch it run, put a breakpoint in `App.Run` or `Connect`, press F5 in VSCodium, and step through.
