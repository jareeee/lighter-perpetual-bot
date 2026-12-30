// Package signer signs with an API key of Lighter. It is the only package
// that uses Lighter's SDK. What it can sign is an order, the cancel of an
// order and an auth token for reading. The SDK can also sign withdrawals,
// transfers and key changes; they are out of reach from here on purpose.
package signer

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	sdk "github.com/elliottech/lighter-go/signer"
)

// Chain says which exchange a signature is for.
type Chain uint32

const (
	Mainnet Chain = 304
	Testnet Chain = 300
)

// Key is an API key of one account.
type Key struct {
	manager *sdk.ECDSAKeyManager
	chain   Chain
	account int64 // its index on Lighter
	index   uint8 // of the key, within the account
}

// Format keeps the key and the account out of every kind of printing.
func (k *Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "signer.Key") }

// Address is what Lighter shows for the key in place of its public key, in
// lower case. It says that a key file and a registered key belong together.
func (k *Key) Address() string {
	address := k.manager.Address()
	return "0x" + hex.EncodeToString(address[:])
}

// Load reads a key from a file that holds nothing but the 64 hex digits of an
// ECDSA key. It refuses a file that another user can reach or that lies in a
// Git repository. No error shows what is in the file.
func Load(path string, chain Chain, account int64, index uint8) (*Key, error) {
	if chain != Mainnet && chain != Testnet {
		return nil, fmt.Errorf("signer: unknown chain %d", chain)
	}
	text, err := readPrivate(path)
	if err != nil {
		return nil, fmt.Errorf("signer: key file: %w", err)
	}
	text = strings.TrimPrefix(strings.TrimSpace(text), "0x")
	raw, err := hex.DecodeString(text)
	if err == nil && len(raw) == 40 {
		return nil, errors.New("signer: this is a Schnorr key, which Lighter stops accepting: create an ECDSA key")
	} else if err != nil || len(raw) != 32 {
		return nil, errors.New("signer: the key file must hold 64 hex digits and nothing else")
	}
	manager, err := sdk.NewECDSAKeyManager(text)
	if err != nil {
		return nil, errors.New("signer: the key file holds no valid ECDSA key") // err may quote it
	}
	return &Key{manager: manager, chain: chain, account: account, index: index}, nil
}

func readPrivate(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", err
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "", errors.New("it is inside a Git repository: move it out")
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat() // of the open file, which nobody can swap
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("it is not a regular file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("other users can reach it: run chmod 600 on it")
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); !ok || int(owner.Uid) != os.Geteuid() {
		return "", errors.New("it belongs to another user")
	}
	data, err := io.ReadAll(io.LimitReader(f, 1024))
	return string(data), err
}
