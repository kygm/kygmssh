# Coding standards

Short on purpose. When in doubt, make the code read like a sentence.

## Formatting

- `gofmt` decides all Go formatting. Don't argue with it; the build fails if a file isn't formatted.
- VSCodium formats on save (see `.vscode/settings.json`). To format by hand: `gofmt -w .`
- `.editorconfig` covers everything else: tabs in Go, spaces in Markdown, scripts and JSON.

## Naming (.NET style)

| Kind | Style | Example |
|---|---|---|
| Types, functions, methods, constants, package-level variables, struct fields | PascalCase | `Vault`, `DeriveKey`, `MaximumFileSize` |
| Local variables and parameters | camelCase | `machineCount`, `vaultPath` |
| Method receivers | The type name in camelCase, never one letter | `func (vault *Vault) Save()` |
| Errors | `Err` + what went wrong | `ErrWrongPasswordOrDamaged` |
| Booleans | Read as a question | `isNewVault`, `addressChanged`, `wasAsked` |

- **No single-letter names**, including loop indexes (`index`, `position`) and receivers.
- **No abbreviations** (`password` not `pw`, `connection` not `conn`, `buffer` not `buf`).
- **One exception:** `err` for errors, because `error` is Go's built-in type name and can't be used.
- Instead of Go's usual `ok`, name what is being checked: `chunk, isOpen := <-keyboard.Chunks`.

Go normally uses lowercase names for anything private. kygmssh is a single program (`package main`)
that nothing else imports, so capitalisation has no effect and .NET style is used throughout.

## Comments

- **Don't comment what the name already says.** `func DeriveKey(...)` needs no comment.
- **Do comment** when the name can't say it: a reason, a security decision, or a surprising behaviour.
  Good: `// Certificates are left out on purpose: they change whenever they are re-issued.`
- If a comment explains *what* a block does, try extracting the block into a well-named function instead.

## Structure

- **Small functions that do one thing.** If you need "and" to describe it, split it.
- **Return errors, don't panic.** Only an impossible state (a bug) may panic.
- **Check every error** straight after the call that returns it.
- **Name intermediate conditions** instead of writing long `if` expressions:
  `remoteShellExitedNormally := err == nil || errors.As(err, &exitError)`
- **Messages to the user** are plain English sentences with no jargon, and errors start lowercase
  (`ToSentence` capitalises them when shown).

## Security rules

- Use only the Go standard library and `golang.org/x/...` packages. Ask before adding anything else.
- Never write your own cryptography. Use `vault.go`'s functions.
- `Wipe` password byte slices as soon as they are no longer needed.
- Never log, print or store a secret anywhere except inside the encrypted vault.
- Run all text that comes from a server through `RemoveControlCharacters` before showing it.

## Before committing

Run the build script for your system. It checks formatting, runs `go vet` and all tests, then builds:

```powershell
powershell -ExecutionPolicy Bypass -File .\build-windows.ps1
```

```bash
./build-linux.sh
```
