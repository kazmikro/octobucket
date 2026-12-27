package source

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

var errSwapFails = errors.New("the storage fails")

// swapStorage is a storage whose rename refuses an existing target. Of its
// calls, counted from 1, those in fail fail, and all from goneFrom on.
type swapStorage struct {
	files    map[string]string
	calls    int
	fail     []int
	goneFrom int
}

func (s *swapStorage) fails() bool {
	s.calls++
	return slices.Contains(s.fail, s.calls) || (s.goneFrom > 0 && s.calls >= s.goneFrom)
}

func (s *swapStorage) ops() SwapOps {
	return SwapOps{
		Rename: func(from, to string) error {
			if s.fails() {
				return errSwapFails
			}
			content, ok := s.files[from]
			if !ok {
				return fmt.Errorf("%s: %w", from, ErrNotFound)
			}
			if _, taken := s.files[to]; taken {
				return fmt.Errorf("%s: %w", to, ErrExists)
			}
			delete(s.files, from)
			s.files[to] = content
			return nil
		},
		Remove: func(p string) error {
			if s.fails() {
				return errSwapFails
			}
			delete(s.files, p)
			return nil
		},
		Exists: func(p string) (bool, error) {
			if s.fails() {
				return false, errSwapFails
			}
			_, ok := s.files[p]
			return ok, nil
		},
	}
}

// However a replacement in steps fails, the earlier content stays under the
// name of the file, or the error names the file that holds it.
func TestSwapKeepsTheFile(t *testing.T) {
	const (
		tmp, target, backup = "d/.a.tmp", "d/a", "d/.a.bak"
	)
	before := map[string]string{tmp: "new", target: "old"}
	replaced := map[string]string{target: "new"}
	tests := []struct {
		name string
		// The calls of the storage that fail, counted over Swap and PutBack.
		fail     []int
		goneFrom int
		// taken: another file gets the name while the target stands aside.
		taken         bool
		want          map[string]string
		wantErr       bool
		wantDisplaced bool
	}{
		{name: "nothing fails", want: replaced},
		{name: "the target cannot stand aside", fail: []int{1}, want: before, wantErr: true},
		{name: "the file cannot take the name", fail: []int{2}, want: before, wantErr: true},
		{name: "the backup cannot be removed", fail: []int{3},
			want: map[string]string{target: "new", backup: "old"}},
		{name: "the storage is gone before the first step", goneFrom: 1,
			want: before, wantErr: true, wantDisplaced: true},
		{name: "the storage is gone after the target stood aside", goneFrom: 2,
			want: map[string]string{tmp: "new", backup: "old"}, wantErr: true, wantDisplaced: true},
		{name: "the target cannot be put back", fail: []int{2, 5},
			want: map[string]string{tmp: "new", backup: "old"}, wantErr: true, wantDisplaced: true},
		{name: "the name is taken meanwhile", fail: []int{2}, taken: true,
			want:    map[string]string{tmp: "new", backup: "old", target: "of another"},
			wantErr: true, wantDisplaced: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &swapStorage{files: maps.Clone(before), fail: tt.fail, goneFrom: tt.goneFrom}
			err := Swap(s.ops(), tmp, target, backup)
			if err != nil {
				if _, aside := s.files[backup]; aside && tt.taken {
					s.files[target] = "of another"
				}
				err = PutBack(s.ops(), target, backup, err)
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("Swap() and PutBack() = %v, want an error: %v", err, tt.wantErr)
			}
			if !maps.Equal(s.files, tt.want) {
				t.Errorf("files = %v, want %v", s.files, tt.want)
			}
			var displaced *DisplacedError
			if got := errors.As(err, &displaced); got != tt.wantDisplaced {
				t.Fatalf("error = %v, a DisplacedError: %v, want %v", err, got, tt.wantDisplaced)
			}
			if s.files[target] == "old" {
				return
			}
			if err == nil {
				if s.files[target] != "new" {
					t.Errorf("%s = %q after a replacement without error, want the new content", target, s.files[target])
				}
				return
			}
			if displaced == nil {
				t.Fatalf("%s is not as it was and the error is no DisplacedError: %v", target, err)
			}
			if got := s.files["d/"+displaced.Backup]; got != "old" || displaced.Name != "a" {
				t.Errorf("DisplacedError = %+v, its backup holds %q; want the earlier content of a", displaced, got)
			}
			if !strings.Contains(err.Error(), displaced.Backup) || errors.Is(err, errSwapFails) {
				t.Errorf("error = %v, want it to name %s and to wrap nothing", err, displaced.Backup)
			}
		})
	}
}

func TestHiddenNames(t *testing.T) {
	long := strings.Repeat("n", 300)
	for _, name := range []string{TempName("a.txt"), BackupName("a.txt"), TempName(long), BackupName(long)} {
		if !strings.HasPrefix(name, ".") || len(name) > 255 {
			t.Errorf("hidden name %q (%d bytes), want a dot file of at most 255 bytes", name, len(name))
		}
	}
	if tmp, bak := TempName("a.txt"), BackupName("a.txt"); !strings.HasSuffix(tmp, ".octotmp") ||
		!strings.HasSuffix(bak, ".octobak") || !strings.HasPrefix(bak, ".a.txt.") {
		t.Errorf("TempName, BackupName = %q, %q; want names of a.txt that tell them apart", tmp, bak)
	}
}
