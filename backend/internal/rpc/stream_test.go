package rpc

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLineReader(t *testing.T) {
	big := strings.Repeat("z", 200_000) // spans several bufio buffers
	input := "a\r\nb\n\n" + big + "\n" + strings.Repeat("q", 300) + "\nlast"
	lr := NewLineReader(strings.NewReader(input), 250_000)
	want := []string{"a", "b", "", big}
	for _, w := range want {
		got, err := lr.ReadLine()
		if err != nil {
			t.Fatalf("ReadLine() for %.20q: %v", w, err)
		}
		if string(got) != w {
			t.Fatalf("ReadLine() = %.20q, want %.20q", got, w)
		}
	}
	lr.limit = 100
	if _, err := lr.ReadLine(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("ReadLine() over the limit: err = %v, want ErrLineTooLong", err)
	}
	got, err := lr.ReadLine()
	if err != nil {
		t.Fatalf("ReadLine() of the unterminated last line: %v", err)
	}
	if string(got) != "last" {
		t.Fatalf("ReadLine() = %q, want %q", got, "last")
	}
	if _, err := lr.ReadLine(); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadLine() at the end: err = %v, want io.EOF", err)
	}
}
