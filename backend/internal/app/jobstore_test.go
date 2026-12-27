package app

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/jobs"
)

func TestJobStoreKnownCustomerKey(t *testing.T) {
	var asked [2]int
	s := jobStore{needingKey: func(
		_ context.Context, _, _, _ string, recheck, examples int,
	) (encryption.NeedingKey, error) {
		asked = [2]int{recheck, examples}
		return encryption.NeedingKey{Count: 7, Examples: []string{"p/a", "p/b"}}, nil
	}}
	got, err := s.KnownCustomerKey(t.Context(), "c", "b", "p/", 20, 5)
	want := jobs.Remembered{Count: 7, Examples: []string{"p/a", "p/b"}}
	if err != nil || !cmp.Equal(got, want) || asked != [2]int{20, 5} {
		t.Errorf("KnownCustomerKey() = %+v, %v (asked %v); want %+v, nil (asked [20 5])",
			got, err, asked, want)
	}
}
