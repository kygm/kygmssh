package main

// Vault file layout (numbers are little-endian):
//
//	offset  size  field
//	0       7     "KYGMSSH" marker
//	7       1     format version (1)
//	8       4     Argon2id memory in KiB
//	12      4     Argon2id passes
//	16      1     Argon2id threads
//	17      16    salt (random, not secret)
//	33      24    nonce (random, new on every save)
//	57      ...   XChaCha20-Poly1305 ciphertext of the JSON machine list,
//	              followed by its 16-byte authentication tag
//
// The first 57 bytes are readable, but they are passed to the cipher as
// associated data, so changing any of them makes the file fail to open.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	FileMarker      = "KYGMSSH"
	FormatVersion   = 1
	SaltSize        = 16
	KeySize         = chacha20poly1305.KeySize
	NonceSize       = chacha20poly1305.NonceSizeX
	HeaderSize      = len(FileMarker) + 1 + 4 + 4 + 1 + SaltSize + NonceSize
	MaximumFileSize = 64 << 20
)

var (
	ErrWrongPasswordOrDamaged = errors.New("wrong password or damaged file")
	ErrNotAVault              = errors.New("this is not a kygmssh vault file")
	ErrChangedElsewhere       = errors.New("another copy of kygmssh changed the vault since you unlocked it. Type lock, unlock again, then retry")
)

type KeyDerivationSettings struct {
	MemoryKiB uint32
	Passes    uint32
	Threads   uint8
}

// Tests lower these so they run quickly.
var NewVaultSettings = KeyDerivationSettings{MemoryKiB: 256 * 1024, Passes: 3, Threads: 4}

// Validate rejects settings a tampered file could use to exhaust memory or crash Argon2.
func (settings KeyDerivationSettings) Validate() error {
	threadsValid := settings.Threads >= 1 && settings.Threads <= 16
	passesValid := settings.Passes >= 1 && settings.Passes <= 20
	memoryValid := settings.MemoryKiB >= 8*uint32(settings.Threads) && settings.MemoryKiB <= 2*1024*1024
	if !threadsValid || !passesValid || !memoryValid {
		return ErrWrongPasswordOrDamaged
	}
	return nil
}

type VaultHeader struct {
	Settings KeyDerivationSettings
	Salt     [SaltSize]byte
	Nonce    [NonceSize]byte
}

func NewVaultHeader() VaultHeader {
	header := VaultHeader{Settings: NewVaultSettings}
	FillRandom(header.Salt[:])
	return header
}

func (header VaultHeader) Encode() []byte {
	encoded := make([]byte, 0, HeaderSize)
	encoded = append(encoded, FileMarker...)
	encoded = append(encoded, FormatVersion)
	encoded = binary.LittleEndian.AppendUint32(encoded, header.Settings.MemoryKiB)
	encoded = binary.LittleEndian.AppendUint32(encoded, header.Settings.Passes)
	encoded = append(encoded, header.Settings.Threads)
	encoded = append(encoded, header.Salt[:]...)
	encoded = append(encoded, header.Nonce[:]...)
	return encoded
}

func DecodeHeader(file []byte) (VaultHeader, error) {
	var header VaultHeader
	if len(file) < HeaderSize+chacha20poly1305.Overhead || !bytes.HasPrefix(file, []byte(FileMarker)) {
		return header, ErrNotAVault
	}
	position := len(FileMarker)
	if version := file[position]; version != FormatVersion {
		return header, fmt.Errorf("this vault uses format version %d; this copy of kygmssh only reads version %d", version, FormatVersion)
	}
	position++
	header.Settings.MemoryKiB = binary.LittleEndian.Uint32(file[position:])
	header.Settings.Passes = binary.LittleEndian.Uint32(file[position+4:])
	header.Settings.Threads = file[position+8]
	position += 9
	copy(header.Salt[:], file[position:])
	copy(header.Nonce[:], file[position+SaltSize:])
	return header, header.Settings.Validate()
}

func DeriveKey(password []byte, header VaultHeader) []byte {
	settings := header.Settings
	key := argon2.IDKey(password, header.Salt[:], settings.Passes, settings.MemoryKiB, settings.Threads, KeySize)
	debug.FreeOSMemory() // Returns Argon2's 256 MiB work area to the operating system straight away.
	return key
}

func FillRandom(buffer []byte) {
	if _, err := io.ReadFull(rand.Reader, buffer); err != nil {
		panic("no secure random numbers available: " + err.Error())
	}
}

func Wipe(buffer []byte) {
	for index := range buffer {
		buffer[index] = 0
	}
}

// Encrypt returns a complete vault file, with a new random nonce.
func Encrypt(header VaultHeader, key, plaintext []byte) []byte {
	FillRandom(header.Nonce[:])
	cipher, err := chacha20poly1305.NewX(key)
	if err != nil {
		panic(err) // Only possible with a wrong key length, which would be a bug.
	}
	encodedHeader := header.Encode()
	return cipher.Seal(encodedHeader, header.Nonce[:], plaintext, encodedHeader)
}

func Decrypt(file, key []byte) ([]byte, error) {
	if _, err := DecodeHeader(file); err != nil {
		return nil, err
	}
	cipher, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	encodedHeader := file[:HeaderSize]
	nonce := encodedHeader[HeaderSize-NonceSize:]
	plaintext, err := cipher.Open(nil, nonce, file[HeaderSize:], encodedHeader)
	if err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	return plaintext, nil
}

type Machine struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	HostKey  string `json:"host_key,omitempty"`
}

type VaultContents struct {
	Machines []Machine `json:"machines"`
}

func EncryptMachineList(machines []Machine, header VaultHeader, key []byte) ([]byte, error) {
	sort.Slice(machines, func(first, second int) bool {
		return strings.ToLower(machines[first].Name) < strings.ToLower(machines[second].Name)
	})
	plaintext, err := json.Marshal(VaultContents{Machines: machines})
	if err != nil {
		return nil, err
	}
	defer Wipe(plaintext)
	return Encrypt(header, key, plaintext), nil
}

func DecryptMachineList(file, key []byte) ([]Machine, error) {
	plaintext, err := Decrypt(file, key)
	if err != nil {
		return nil, err
	}
	defer Wipe(plaintext)
	var contents VaultContents
	if err := json.Unmarshal(plaintext, &contents); err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	for _, machine := range contents.Machines {
		if err := machine.Validate(); err != nil {
			return nil, fmt.Errorf("the vault contains a bad entry: %w", err)
		}
	}
	return contents.Machines, nil
}

// Vault is an unlocked vault: its key and decrypted machine list are in memory.
// Change Machines only through Update, so every change is saved.
type Vault struct {
	Path     string
	Header   VaultHeader
	Key      []byte
	Machines []Machine
	FileHash [32]byte
}

func CreateVault(path string, password []byte) (*Vault, error) {
	if FileExists(path) {
		return nil, fmt.Errorf("%s already exists", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	header := NewVaultHeader()
	vault := &Vault{Path: path, Header: header, Key: DeriveKey(password, header)}
	return vault, vault.Save(nil, false)
}

func OpenVault(path string, password []byte) (*Vault, error) {
	file, err := ReadVaultFile(path)
	if err != nil {
		return nil, err
	}
	header, err := DecodeHeader(file)
	if err != nil {
		return nil, err
	}
	key := DeriveKey(password, header)
	machines, err := DecryptMachineList(file, key)
	if err != nil {
		Wipe(key)
		return nil, err
	}
	return &Vault{Path: path, Header: header, Key: key, Machines: machines, FileHash: sha256.Sum256(file)}, nil
}

func ReadVaultFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > MaximumFileSize {
		return nil, ErrNotAVault
	}
	return os.ReadFile(path)
}

// Lock wipes the key from memory. Go can't guarantee every copy of the
// decrypted strings is gone, but nothing keeps a reference to them.
func (vault *Vault) Lock() {
	Wipe(vault.Key)
	vault.Key = nil
	vault.Machines = nil
}

// Update applies change to a copy of the list and saves it.
// If anything fails, nothing changes in memory or on disk.
func (vault *Vault) Update(change func(machines []Machine) ([]Machine, error)) error {
	machines := append([]Machine(nil), vault.Machines...)
	machines, err := change(machines)
	if err != nil {
		return err
	}
	return vault.Save(machines, false)
}

func (vault *Vault) IsMasterPassword(password []byte) bool {
	key := DeriveKey(password, vault.Header)
	defer Wipe(key)
	return subtle.ConstantTimeCompare(key, vault.Key) == 1
}

// ChangePassword re-encrypts both the vault and its backup, so the old
// password opens neither.
func (vault *Vault) ChangePassword(newPassword []byte) error {
	oldHeader, oldKey := vault.Header, vault.Key
	vault.Header = NewVaultHeader()
	vault.Key = DeriveKey(newPassword, vault.Header)
	if err := vault.Save(vault.Machines, true); err != nil {
		Wipe(vault.Key)
		vault.Header, vault.Key = oldHeader, oldKey
		return err
	}
	Wipe(oldKey)
	return nil
}

// Export writes an encrypted copy. With newPassword nil the copy uses the
// current master password: same key and salt, new nonce.
func (vault *Vault) Export(path string, newPassword []byte) error {
	header, key := vault.Header, vault.Key
	if newPassword != nil {
		header = NewVaultHeader()
		key = DeriveKey(newPassword, header)
		defer Wipe(key)
	}
	machines := append([]Machine(nil), vault.Machines...)
	file, err := EncryptMachineList(machines, header, key)
	if err != nil {
		return err
	}
	return WriteFileAtomically(path, file)
}

// ReadExportedVault tries this vault's key first, so a copy exported with the
// same password opens without asking. askPassword is only called if that fails.
func (vault *Vault) ReadExportedVault(path string, askPassword func() ([]byte, error)) ([]Machine, error) {
	file, err := ReadVaultFile(path)
	if err != nil {
		return nil, err
	}
	header, err := DecodeHeader(file)
	if err != nil {
		return nil, err
	}
	if header.Settings == vault.Header.Settings && header.Salt == vault.Header.Salt {
		if machines, err := DecryptMachineList(file, vault.Key); err == nil {
			return machines, nil
		}
	}
	password, err := askPassword()
	if err != nil {
		return nil, err
	}
	defer Wipe(password)
	key := DeriveKey(password, header)
	defer Wipe(key)
	return DecryptMachineList(file, key)
}

// Save replaces the vault file without ever leaving it half-written:
//  1. take an operating system file lock so two copies of kygmssh can't save at once
//  2. refuse if the file changed since it was read
//  3. keep the current version as kygmssh.vault.bak
//  4. write a temporary file, flush it to disk, then swap it in with a rename
func (vault *Vault) Save(machines []Machine, rewriteBackup bool) error {
	file, err := EncryptMachineList(machines, vault.Header, vault.Key)
	if err != nil {
		return err
	}
	unlock, err := LockFile(vault.Path + ".lock")
	if err != nil {
		return fmt.Errorf("could not lock the vault: %w", err)
	}
	defer unlock()

	if err := vault.BackUpCurrentFile(rewriteBackup); err != nil {
		return err
	}
	if err := WriteFileAtomically(vault.Path, file); err != nil {
		return err
	}
	if rewriteBackup {
		if err := WriteFileAtomically(vault.Path+".bak", file); err != nil {
			return fmt.Errorf("password changed, but the backup could not be rewritten: %w", err)
		}
	}
	vault.Machines = machines
	vault.FileHash = sha256.Sum256(file)
	return nil
}

// BackUpCurrentFile also checks that no other copy of kygmssh changed the file.
func (vault *Vault) BackUpCurrentFile(skipBackup bool) error {
	current, err := os.ReadFile(vault.Path)
	if errors.Is(err, os.ErrNotExist) {
		isNewVault := vault.FileHash == [32]byte{}
		if isNewVault {
			return nil
		}
		return fmt.Errorf("the vault file %s has disappeared", vault.Path)
	}
	if err != nil {
		return err
	}
	if sha256.Sum256(current) != vault.FileHash {
		return ErrChangedElsewhere
	}
	if skipBackup {
		return nil
	}
	if err := WriteFileAtomically(vault.Path+".bak", current); err != nil {
		return fmt.Errorf("could not write the backup: %w", err)
	}
	return nil
}

func WriteFileAtomically(path string, data []byte) error {
	folder := filepath.Dir(path)
	temporaryFile, err := os.CreateTemp(folder, ".kygmssh-*.tmp") // Readable only by you.
	if err != nil {
		return err
	}
	defer os.Remove(temporaryFile.Name()) // Does nothing once the rename has happened.

	if _, err := temporaryFile.Write(data); err != nil {
		temporaryFile.Close()
		return err
	}
	if err := temporaryFile.Sync(); err != nil {
		temporaryFile.Close()
		return err
	}
	if err := temporaryFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryFile.Name(), path); err != nil {
		return err
	}
	FlushFolder(folder)
	return nil
}

// FlushFolder makes a rename survive a power cut on Linux. Windows doesn't need it.
func FlushFolder(folder string) {
	if handle, err := os.Open(folder); err == nil {
		handle.Sync()
		handle.Close()
	}
}
