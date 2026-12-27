package fsops

import "testing"

func TestJoinUnder(t *testing.T) {
	tests := []struct{ to, base, p, want string }{
		{"b", "a", "a/x/y", "b/x/y"},
		{"b", "a", "a", "b"},
		{"", "a", "a/x", "x"},
		{"b", "", "x/y", "b/x/y"},
	}
	for _, tt := range tests {
		if got := JoinUnder(tt.to, tt.base, tt.p); got != tt.want {
			t.Errorf("JoinUnder(%q, %q, %q) = %q, want %q", tt.to, tt.base, tt.p, got, tt.want)
		}
	}
}

func TestIsWithin(t *testing.T) {
	tests := []struct {
		p, base string
		want    bool
	}{
		{"a/b", "a", true}, {"a", "a", true}, {"ab", "a", false}, {"x", "", true},
	}
	for _, tt := range tests {
		if got := IsWithin(tt.p, tt.base); got != tt.want {
			t.Errorf("IsWithin(%q, %q) = %v, want %v", tt.p, tt.base, got, tt.want)
		}
	}
}
