# kygmssh

Saved SSH logins in an encrypted vault. One program file, Windows and Linux.

## Download

Get the program from the [latest release](https://github.com/kygm/kygmssh/releases/latest), under
**Assets**. You don't need to install Go or anything else.

| System | File |
|---|---|
| Windows | `kygmssh.exe` |
| Linux, most PCs (Intel/AMD) | `kygmssh-linux-amd64` |
| Linux on 64-bit ARM, e.g. Raspberry Pi | `kygmssh-linux-arm64` |

- **Windows:** double-click `kygmssh.exe`. If SmartScreen warns you (the program is unsigned),
  click **More info**, then **Run anyway**.
- **Linux:** in the download folder, run `chmod +x kygmssh-linux-amd64` once, then
  `./kygmssh-linux-amd64`. On ARM, use the ARM file's name instead.

To update, replace the file with the one from a newer release. To run `kygmssh` from any folder,
put the file in a folder on your PATH, or build and install it as below.

`SHA256SUMS.txt` in each release lists the files' checksums, if you want to check your download.

## Installing from source

### 1. Install Go

Go is the language kygmssh is written in. You only need it to build kygmssh, not to use it.

- **Windows:** open PowerShell and run `winget install GoLang.Go`.
  Or download the installer from https://go.dev/dl/
- **Ubuntu:** `sudo snap install go --classic`
- **Other Linux:** follow https://go.dev/doc/install

Close the terminal and open a new one, then check it worked:

```
go version
```

### 2. Get the kygmssh folder

With git:

```
git clone https://github.com/kygm/kygmssh.git
cd kygmssh
```

Without git: on https://github.com/kygm/kygmssh click **Code**, then **Download ZIP**, unzip it, and open
a terminal **inside the unzipped folder** (the one containing `go.mod`).

### 3. Build and install

```
go run ./installer
```

This builds kygmssh and adds it to your PATH, so you can run it from any folder. It installs
just for you, without administrator rights or `sudo`:

| System | Installed to |
|---|---|
| Windows | `%LOCALAPPDATA%\Programs\kygmssh\kygmssh.exe` |
| Linux | `~/.local/bin/kygmssh` |

### 4. Run it

Open a **new** terminal window (the old one doesn't know about the PATH change yet) and type:

```
kygmssh
```

### Updating and uninstalling

- **Update:** run `git pull`, then `go run ./installer` again from the kygmssh folder.
- **Uninstall:** run `go run ./installer uninstall`. Your vault is kept; delete the `.kygmssh`
  folder in your user folder if you want it gone too.

### Without installing

You can also build the program files and copy one anywhere you like (see [Building](#building)).
On Linux, make it runnable once with `chmod +x kygmssh`.

## Getting started

Run `kygmssh`. The first time, it asks where to keep the vault and for a master password.

```
KYGMSSH> add web01
Address (host name or IP): 192.168.1.10
Port [22]:
User name: admin
Password (or just Enter to type it at each login):
Added web01. Type connect web01 to log in.

KYGMSSH> connect web01
```

You can also run one command directly: `kygmssh connect web01`, `kygmssh list`.

## Commands

| Command | What it does |
|---|---|
| `list` | Show all machines |
| `add [name]` | Add a machine; you're asked for the details |
| `connect <name or #>` | Log in |
| `show <name>` | Details, password hidden |
| `show password <name>` | Show the saved password |
| `edit <name>` | Change details (Enter keeps each current value) |
| `remove <name>` | Delete a machine (asks first) |
| `forget identity <name>` | Forget a server's approved identity, after a reinstall |
| `export [file]` | Write an encrypted copy |
| `import [file]` | Merge machines from an exported copy |
| `change password` | Change the master password |
| `lock` | Lock now |
| `help`, `exit` | |

Commands can be shortened when it's unambiguous: `con web01`, `li`.
Machines can be picked by their number in `list`. Up arrow recalls commands.
Ctrl+C cancels a question; at the main prompt it exits.

## Logging in

- **First login:** you're shown the server's identity (its host key fingerprint) and asked to trust it.
  To check it, run `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the server.
- **Later logins:** if the identity is different, kygmssh stops *before sending any password*
  and warns you. If you know the server was reinstalled, use `forget identity <name>`.
- **Passwords:** the saved one is tried first. Otherwise you're asked, and after a successful
  login you're offered to save it. Wrong passwords are never saved.
- **Two-step logins:** codes and other questions from the server are shown to you to answer.
- **Dead connections:** if the server stops answering for about a minute the session ends,
  so you're never stuck.
- Only password logins are supported (not SSH key files).

## Where things are kept

kygmssh uses `kygmssh.vault` **next to the program** if one is there (portable use, e.g. a
USB stick); otherwise `.kygmssh\kygmssh.vault` in your user folder. It prints the path when it starts.

| File | |
|---|---|
| `kygmssh.vault` | The vault |
| `kygmssh.vault.bak` | The previous version, also encrypted |
| `kygmssh.vault.lock` | Empty; stops two copies of kygmssh saving at once |

**Restoring the backup:** close kygmssh, then rename `kygmssh.vault.bak` to `kygmssh.vault`.

## How it's protected

- **Master password → key:** Argon2id, 256 MiB of memory, 3 passes, 4 threads, random
  16-byte salt. Each guess an attacker makes costs the same, which makes guessing slow and expensive.
- **Encryption:** XChaCha20-Poly1305 with a 256-bit key and a new random 24-byte nonce on
  every save. Everything is encrypted: names, addresses, users, passwords, server identities.
- **Tamper-proof:** changing any byte of the file, including the readable header, makes it
  fail to open. Every single-byte change is tested.
- **Safe saving:** written to a temp file, flushed to disk, then swapped in, so a crash or
  power cut can't leave a half-written vault. If another copy of kygmssh changed the vault since
  you unlocked it, saving is refused instead of overwriting it.
- **Auto-lock:** after 10 minutes idle at the prompt, the key is wiped and the screen cleared.
- **Changing the master password** re-encrypts the vault *and* its backup. Copies you exported
  earlier still open with the old password; delete them if that matters.
- All cryptography comes from Go's official `golang.org/x/crypto`; nothing is home-made.

There is **no way to recover the vault if you forget the master password**.

### What it can't protect against

- **Weak master passwords:** if someone copies the vault file, a weak password is the weak
  point. Several random words are better than one clever short password.
- **Malware or a keylogger** on a computer where you unlock the vault.
- **Memory:** Go can't guarantee every copy of a secret is wiped from memory; kygmssh clears what it can.
  On Linux it also blocks crash dumps and memory reading by other non-root programs.
- **Old copies:** someone who can write to your disk could put back an older vault file, and
  kygmssh can't tell. The file size also hints at how many machines are saved.
- **Unsigned program:** Windows SmartScreen may warn the first time you run it on another PC.

## Editing the code

VSCodium works well. Open the `kygmssh` folder, and accept the recommended **Go** extension
(`golang.go`, from the Open VSX marketplace). When it asks to install its tools (`gopls`, `dlv`,
`staticcheck`), say yes. You then get:

- **Go to definition, find references and rename**, like in Visual Studio.
- **Format on save** (gofmt), set in `.vscode/settings.json`.
- **Debugging:** press F5 and choose *Run kygmssh*. It runs in the integrated terminal because
  kygmssh needs a real console. Breakpoints work, and you can step into the crypto library too.
- **Tests:** the *run test* and *debug test* links above each `Test...` function.

Coding conventions are in [CODING_STANDARDS.md](CODING_STANDARDS.md).

## Building

You need Go 1.27 or newer: https://go.dev/dl/ (on Windows: `winget install GoLang.Go`).
Each script checks formatting, runs `go vet` and all tests, builds into `dist`, and prints SHA-256 hashes.

**Windows** builds `dist\kygmssh.exe`:

```powershell
powershell -ExecutionPolicy Bypass -File .\build-windows.ps1
```

**Linux** builds `dist/kygmssh` and `dist/kygmssh-linux-arm64`. It also works in Git Bash or WSL on Windows:

```bash
./build-linux.sh
```

To run the tests on their own: `go test ./...`

## The code

For the full walkthrough of how execution flows through these files, see [HOW_IT_WORKS.md](HOW_IT_WORKS.md).

| File | What's in it |
|---|---|
| `vault.go` | Encryption and saving: the part to read most carefully |
| `ssh.go` | Logging in, server identity checks, the remote session |
| `commands.go` | The `KYGMSSH>` prompt and every command |
| `console.go` | Keyboard input, prompts, password entry |
| `machine.go` | Checking entries, finding machines by name or number |
| `main.go` | Startup and finding the vault |
| `platform_windows.go`, `platform_linux.go` | The few system-specific parts |
| `*_test.go` | Tests, including full sessions against a real SSH server |
| `installer/` | The `go run ./installer` program that builds kygmssh and adds it to your PATH |

## License

kygmssh is free software under the [GNU General Public License v3.0](LICENSE).
