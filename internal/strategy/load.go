package strategy

import (
	"crypto/sha256"
	"os"
)

// Load reads and parses the strategy file at path. It also returns the
// SHA-256 of the file bytes, which fixtures use to name the strategy they
// were made from.
//
// The hash is returned even when parsing fails, so a caller can report a
// hash mismatch first if it wants to. A read error is returned as is, not
// as an *InvalidError: the file was never seen, so it cannot be invalid.
func Load(path string) (Strategy, [32]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Strategy{}, [32]byte{}, err
	}
	sum := sha256.Sum256(data)
	s, err := Parse(data)
	return s, sum, err
}
