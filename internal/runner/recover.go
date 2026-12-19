package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Recover makes the recordings in root agree with the stored account s before
// Live goes on from it. Call it with the account's lock held.
//
// If the process ended between storing its last step and keeping the
// recording, Recover keeps it now. It is an error if the recordings end in
// another state: they are of another account with the same id, for example one
// in a database that was deleted.
func Recover(root string, s paper.State) error {
	entries, err := os.ReadDir(root) // sorted by name
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var last *stepRecord // of the newest kept step
	var loose []string   // the partial ones after it
	for _, entry := range entries {
		name, isPartial := strings.CutSuffix(entry.Name(), partial)
		if _, err := time.Parse(stepLayout, name); err != nil {
			continue
		}
		if isPartial {
			loose = append(loose, filepath.Join(root, name))
			continue
		}
		rec, err := readRecord(filepath.Join(root, name))
		if err != nil {
			return fmt.Errorf("a recorded step cannot be read: %w; %s", err, remedy(root))
		}
		last, loose = &rec, nil
	}
	if last != nil && last.After.Equal(s) {
		return nil
	}
	// The newest first: a step that was not stored may have been taken again.
	for _, dir := range slices.Backward(loose) {
		rec, err := readRecord(dir + partial)
		if err != nil {
			continue // it was cut short before it could be stored
		}
		if rec.After.Equal(s) && (last == nil || rec.Before.Equal(last.After)) {
			return os.Rename(dir+partial, dir)
		}
	}
	if last != nil {
		return fmt.Errorf("the recordings do not end where the stored account is; %s", remedy(root))
	}
	return nil
}

func remedy(root string) string {
	return fmt.Sprintf("use a new account, or move %s away: the account then goes on, and a replay starts from here", root)
}
