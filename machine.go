package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode"
)

const DefaultSshPort = 22

// These words have a meaning in commands ("show password nas"), so they can't be machine names.
var ReservedNames = map[string]bool{"password": true, "identity": true}

func ValidateName(name string) error {
	if name == "" {
		return errors.New("the name can't be empty")
	}
	if len(name) > 64 {
		return errors.New("the name can be at most 64 characters")
	}
	for _, character := range name {
		isAllowedSymbol := character == '-' || character == '_' || character == '.'
		isAsciiLetterOrDigit := character < 128 && (unicode.IsLetter(character) || unicode.IsDigit(character))
		if !isAllowedSymbol && !isAsciiLetterOrDigit {
			return errors.New("names can only use letters, digits, - _ and .")
		}
	}
	if _, err := strconv.Atoi(name); err == nil {
		return errors.New("a name can't be only a number, because numbers pick machines from the list")
	}
	if ReservedNames[strings.ToLower(name)] {
		return fmt.Errorf("%q is a command word and can't be a name", name)
	}
	return nil
}

func ValidateAddress(address string) error {
	if address == "" {
		return errors.New("the address can't be empty")
	}
	if len(address) > 253 {
		return errors.New("the address is too long")
	}
	for _, character := range address {
		isForbidden := character <= ' ' || character == 0x7f || character == '@' || character == '/' || character == '\\'
		if isForbidden || !unicode.IsPrint(character) {
			return errors.New("enter just a host name or IP address, like 192.168.1.10 or nas.local")
		}
	}
	return nil
}

func ValidatePort(text string) error {
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("the port must be a number from 1 to 65535")
	}
	return nil
}

// SplitAddress accepts "host", "host:port", "[ipv6]:port" and a bare IPv6 address.
// The port is 0 when none was given.
func SplitAddress(text string) (host string, port int, err error) {
	text = strings.TrimSpace(text)
	if hostPart, portPart, splitErr := net.SplitHostPort(text); splitErr == nil {
		if err := ValidatePort(portPart); err != nil {
			return "", 0, err
		}
		port, _ = strconv.Atoi(portPart)
		return hostPart, port, ValidateAddress(hostPart)
	}
	host = strings.TrimSuffix(strings.TrimPrefix(text, "["), "]")
	return host, 0, ValidateAddress(host)
}

func ValidateUser(user string) error {
	if user == "" {
		return errors.New("the user name can't be empty")
	}
	isSpaceOrControl := func(character rune) bool { return character == ' ' || !unicode.IsPrint(character) }
	if len(user) > 128 || strings.IndexFunc(user, isSpaceOrControl) >= 0 {
		return errors.New("the user name can't contain spaces or control characters")
	}
	return nil
}

func ValidateMachinePassword(password string) error {
	if strings.IndexFunc(password, unicode.IsControl) >= 0 {
		return errors.New("the password can't contain control characters")
	}
	return nil
}

func (machine Machine) Validate() error {
	if err := ValidateName(machine.Name); err != nil {
		return err
	}
	if err := ValidateAddress(machine.Address); err != nil {
		return err
	}
	if err := ValidatePort(strconv.Itoa(machine.Port)); err != nil {
		return err
	}
	if err := ValidateUser(machine.User); err != nil {
		return err
	}
	return ValidateMachinePassword(machine.Password)
}

// Target is how a machine is shown to the user, like root@nas.local or root@nas.local:2222.
func (machine Machine) Target() string {
	return machine.User + "@" + machine.HostAndPort(false)
}

func (machine Machine) HostAndPort(includeDefaultPort bool) string {
	if includeDefaultPort || machine.Port != DefaultSshPort {
		return net.JoinHostPort(machine.Address, strconv.Itoa(machine.Port))
	}
	return machine.Address
}

func FindMachine(machines []Machine, nameOrNumber string) (int, error) {
	if number, err := strconv.Atoi(nameOrNumber); err == nil {
		if number < 1 || number > len(machines) {
			return -1, fmt.Errorf("there is no machine number %d. Type list to see them", number)
		}
		return number - 1, nil
	}
	for index, machine := range machines {
		if strings.EqualFold(machine.Name, nameOrNumber) {
			return index, nil
		}
	}
	return -1, fmt.Errorf("there is no machine called %q. Type list to see them", nameOrNumber)
}

// RemoveControlCharacters cleans text a server sends, so it can't move the
// cursor, rewrite the screen or imitate kygmssh's own prompts.
func RemoveControlCharacters(text string) string {
	return strings.Map(func(character rune) rune {
		if character == '\n' || character == '\t' || unicode.IsPrint(character) {
			return character
		}
		return -1
	}, text)
}
