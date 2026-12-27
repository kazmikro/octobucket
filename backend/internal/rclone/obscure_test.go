package rclone

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// rclone itself must read back what Obscure writes.
func TestObscureRevealsWithRclone(t *testing.T) {
	bin, err := Find(context.Background(), "")
	if err != nil {
		t.Skipf("rclone not found: %v", err)
	}
	for _, give := range []string{"octo-ftp-secret-0001", "", "пароль с пробелами & ;:'\""} {
		obscured, err := Obscure(give)
		if err != nil {
			t.Fatalf("Obscure(%q) = %v", give, err)
		}
		// The obscured text may begin with "-", which rclone would read as a flag.
		out, err := exec.Command(bin.Path, "reveal", "--", obscured).Output()
		if err != nil {
			t.Fatalf("rclone reveal %s: %v", obscured, err)
		}
		if got := strings.TrimSuffix(string(out), "\n"); got != give {
			t.Errorf("rclone reveal(Obscure(%q)) = %q", give, got)
		}
	}
}
