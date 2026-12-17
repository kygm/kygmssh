package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func init() {
	NewVaultSettings = KeyDerivationSettings{MemoryKiB: 64, Passes: 1, Threads: 1}
}

var TestPassword = []byte("correct horse battery staple")

func NewTestVault(test *testing.T) *Vault {
	test.Helper()
	vault, err := CreateVault(filepath.Join(test.TempDir(), VaultFileName), TestPassword)
	if err != nil {
		test.Fatal(err)
	}
	err = vault.Update(func(machines []Machine) ([]Machine, error) {
		web01 := Machine{Name: "web01", Address: "10.0.0.5", Port: 22, User: "admin", Password: "s3cret-p@ss"}
		return append(machines, web01), nil
	})
	if err != nil {
		test.Fatal(err)
	}
	return vault
}

func TestVaultOpensWithItsPassword(test *testing.T) {
	vault := NewTestVault(test)
	reopened, err := OpenVault(vault.Path, TestPassword)
	if err != nil {
		test.Fatal(err)
	}
	if len(reopened.Machines) != 1 || reopened.Machines[0].Password != "s3cret-p@ss" {
		test.Fatalf("got %+v", reopened.Machines)
	}
}

func TestNothingIsReadableInTheFile(test *testing.T) {
	vault := NewTestVault(test)
	file, _ := os.ReadFile(vault.Path)
	for _, secret := range []string{"web01", "10.0.0.5", "admin", "s3cret"} {
		if bytes.Contains(file, []byte(secret)) {
			test.Errorf("%q is readable in the vault file", secret)
		}
	}
}

func TestWrongPasswordIsRejected(test *testing.T) {
	vault := NewTestVault(test)
	if _, err := OpenVault(vault.Path, []byte("correct horse battery stapl")); err != ErrWrongPasswordOrDamaged {
		test.Fatalf("got %v, want ErrWrongPasswordOrDamaged", err)
	}
}

func TestChangingAnyByteStopsTheFileOpening(test *testing.T) {
	vault := NewTestVault(test)
	file, _ := os.ReadFile(vault.Path)
	for position := range file {
		tampered := bytes.Clone(file)
		tampered[position] ^= 0x01
		if _, err := DecryptMachineList(tampered, vault.Key); err == nil {
			test.Fatalf("changing byte %d went unnoticed", position)
		}
	}
	for _, length := range []int{0, 10, HeaderSize, len(file) - 1} {
		if _, err := DecryptMachineList(file[:length], vault.Key); err == nil {
			test.Fatalf("a file cut to %d bytes opened", length)
		}
	}
}

func TestTamperedSettingsAreRejected(test *testing.T) {
	for _, settings := range []KeyDerivationSettings{
		{MemoryKiB: 64, Passes: 0, Threads: 1},
		{MemoryKiB: 64, Passes: 1, Threads: 0},
		{MemoryKiB: 0xFFFFFFFF, Passes: 1, Threads: 1},
		{MemoryKiB: 64, Passes: 1000000, Threads: 1},
	} {
		if settings.Validate() == nil {
			test.Errorf("%+v was accepted", settings)
		}
	}
}

func TestEverySaveUsesANewNonceAndKeepsABackup(test *testing.T) {
	vault := NewTestVault(test)
	before, _ := os.ReadFile(vault.Path)
	vault.Update(func(machines []Machine) ([]Machine, error) { return machines, nil })
	after, _ := os.ReadFile(vault.Path)

	nonceStart := HeaderSize - NonceSize
	if bytes.Equal(before[nonceStart:HeaderSize], after[nonceStart:HeaderSize]) {
		test.Fatal("nonce was reused")
	}
	backup, _ := os.ReadFile(vault.Path + ".bak")
	if !bytes.Equal(before, backup) {
		test.Fatal("the backup is not the previous version")
	}
}

func TestSaveRefusesToOverwriteAnotherCopysChanges(test *testing.T) {
	vault := NewTestVault(test)
	otherCopy, _ := OpenVault(vault.Path, TestPassword)
	otherCopy.Update(func(machines []Machine) ([]Machine, error) { return machines[:0], nil })

	err := vault.Update(func(machines []Machine) ([]Machine, error) { return machines, nil })
	if err != ErrChangedElsewhere {
		test.Fatalf("got %v", err)
	}
	if len(vault.Machines) != 1 {
		test.Fatal("a failed save changed the list in memory")
	}
}

func TestChangePasswordLocksOutTheOldOneEverywhere(test *testing.T) {
	vault := NewTestVault(test)
	newPassword := []byte("a whole new passphrase")
	if !vault.IsMasterPassword(TestPassword) || vault.IsMasterPassword(newPassword) {
		test.Fatal("IsMasterPassword is wrong")
	}
	if err := vault.ChangePassword(newPassword); err != nil {
		test.Fatal(err)
	}
	if _, err := OpenVault(vault.Path, TestPassword); err != ErrWrongPasswordOrDamaged {
		test.Fatal("the old password still opens the vault")
	}
	if _, err := OpenVault(vault.Path, newPassword); err != nil {
		test.Fatal(err)
	}
	if _, err := OpenVault(vault.Path+".bak", TestPassword); err != ErrWrongPasswordOrDamaged {
		test.Fatal("the old password still opens the backup")
	}
}

func TestExportAndImport(test *testing.T) {
	vault := NewTestVault(test)
	folder := test.TempDir()
	wasAsked := false
	askPassword := func() ([]byte, error) {
		wasAsked = true
		return []byte("export password!"), nil
	}

	samePasswordCopy := filepath.Join(folder, "same.vault")
	if err := vault.Export(samePasswordCopy, nil); err != nil {
		test.Fatal(err)
	}
	machines, err := vault.ReadExportedVault(samePasswordCopy, askPassword)
	if err != nil || len(machines) != 1 || wasAsked {
		test.Fatalf("same-password copy: %v %v asked=%v", machines, err, wasAsked)
	}

	otherPasswordCopy := filepath.Join(folder, "other.vault")
	if err := vault.Export(otherPasswordCopy, []byte("export password!")); err != nil {
		test.Fatal(err)
	}
	if _, err := OpenVault(otherPasswordCopy, TestPassword); err != ErrWrongPasswordOrDamaged {
		test.Fatal("the master password opens a copy exported with another password")
	}
	machines, err = vault.ReadExportedVault(otherPasswordCopy, askPassword)
	if err != nil || len(machines) != 1 || !wasAsked {
		test.Fatalf("other-password copy: %v %v asked=%v", machines, err, wasAsked)
	}
}

func TestMachineValidation(test *testing.T) {
	valid := Machine{Name: "nas-1.home", Address: "nas.local", Port: 22, User: "root"}
	if err := valid.Validate(); err != nil {
		test.Fatal(err)
	}
	for _, invalid := range []Machine{
		{Name: "12", Address: "a", Port: 22, User: "u"},
		{Name: "password", Address: "a", Port: 22, User: "u"},
		{Name: "a b", Address: "a", Port: 22, User: "u"},
		{Name: "a", Address: "root@a", Port: 22, User: "u"},
		{Name: "a", Address: "a\x1b[2J", Port: 22, User: "u"},
		{Name: "a", Address: "a", Port: 0, User: "u"},
		{Name: "a", Address: "a", Port: 22, User: ""},
	} {
		if invalid.Validate() == nil {
			test.Errorf("%+v was accepted", invalid)
		}
	}
}

func TestSplitAddress(test *testing.T) {
	expectedHosts := map[string]string{"10.0.0.1:2222": "10.0.0.1", "[::1]:22": "::1", "::1": "::1", "nas": "nas"}
	for input, expectedHost := range expectedHosts {
		if host, _, err := SplitAddress(input); err != nil || host != expectedHost {
			test.Errorf("SplitAddress(%q) = %q, %v", input, host, err)
		}
	}
}

func TestRemoveControlCharacters(test *testing.T) {
	if RemoveControlCharacters("ok\x1b[2Jbad\x07") != "ok[2Jbad" {
		test.Error("control characters were left in")
	}
}
