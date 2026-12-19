package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

func TestRecover(t *testing.T) {
	loosen := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Rename(dir, dir+partial); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name   string
		setup  func(t *testing.T, dirs []string)
		stored int // the stored account is as after this many steps
		market int
		kept   int
		want   string
	}{
		{"in agreement", nil, 3, 7, 3, ""},
		{"stored but not kept", func(t *testing.T, dirs []string) { loosen(t, dirs[2]) }, 3, 7, 3, ""},
		{"the first step stored but not kept", func(t *testing.T, dirs []string) {
			loosen(t, dirs[0])
			_, _ = os.RemoveAll(dirs[1]), os.RemoveAll(dirs[2])
		}, 1, 7, 1, ""},
		{"recorded but not stored", func(t *testing.T, dirs []string) { loosen(t, dirs[2]) }, 2, 7, 2, ""},
		{"cut short", func(t *testing.T, dirs []string) {
			loosen(t, dirs[2])
			if err := os.Remove(filepath.Join(dirs[2]+partial, stepFile)); err != nil {
				t.Fatal(err)
			}
		}, 2, 7, 2, ""},
		{"two steps missing", func(t *testing.T, dirs []string) { loosen(t, dirs[1]); loosen(t, dirs[2]) }, 3, 7, 1, "do not end where"},
		{"another database", nil, 0, 7, 3, "do not end where"},
		{"another market", nil, 3, 8, 3, "market 7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dirs := record(t, root, 3)
			states := []paper.State{held()}
			for _, dir := range dirs {
				rec, err := readRecord(dir)
				if err != nil {
					t.Fatal(err)
				}
				states = append(states, rec.After)
			}
			if tt.setup != nil {
				tt.setup(t, dirs)
			}
			r := exampleRunner(t, nil)
			r.MarketID = tt.market
			err := r.Recover(root, states[tt.stored])
			if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Recover = %v, want %q", err, tt.want)
			}
			kept := 0
			entries, _ := os.ReadDir(root)
			for _, entry := range entries {
				if _, err := time.Parse(stepLayout, entry.Name()); err == nil {
					kept++
				}
			}
			if kept != tt.kept {
				t.Errorf("%d steps kept, want %d", kept, tt.kept)
			}
		})
	}
	if err := exampleRunner(t, nil).Recover(filepath.Join(t.TempDir(), "none"), held()); err != nil {
		t.Errorf("Recover of a new account = %v", err)
	}
}
