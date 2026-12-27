package rclone

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"time"

	"octobucket/backend/internal/rpc"
)

// The oldest supported rclone (JSON logs, --combined on sync).
const (
	minMajor = 1
	minMinor = 60
	minPatch = 0
)

type Binary struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	// guard is the octod executable that keeps rclone from outliving the
	// backend where the kernel cannot (see Guarded).
	guard string
}

// Guarded runs rclone through exe, the octod executable (see Helper), on
// systems without a parent-death signal or job object; elsewhere it changes
// nothing. Without a guard rclone may keep running after a killed backend.
func (b Binary) Guarded(exe string) Binary {
	b.guard = exe
	return b
}

var versionRe = regexp.MustCompile(`rclone v(\d+)\.(\d+)\.(\d+)`)

// Find locates rclone: override (from $OCTOD_RCLONE) if set, else the
// Flatpak bundle, then next to the octod executable (the macOS app bundle),
// then $PATH; and checks its version.
func Find(ctx context.Context, override string) (Binary, error) {
	var candidates []string
	if override != "" {
		candidates = append(candidates, override)
	} else {
		candidates = append(candidates, "/app/bin/rclone")
		if exe, err := os.Executable(); err == nil {
			name := "rclone"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			candidates = append(candidates, filepath.Join(filepath.Dir(exe), name))
		}
		if p, err := exec.LookPath("rclone"); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		// --config "": even `rclone version` would otherwise create ~/.config/rclone.
		vcmd := exec.CommandContext(vctx, p, "version", "--config", "")
		vcmd.Env = Spec{}.environment()
		out, err := vcmd.Output()
		cancel()
		if err != nil {
			return Binary{}, rpc.Errorf(rpc.KindNotImplemented,
				"rclone at %s does not run: %v", p, err)
		}
		m := versionRe.FindStringSubmatch(string(out))
		if m == nil {
			return Binary{}, rpc.Errorf(rpc.KindNotImplemented,
				"cannot read the rclone version from %s", p)
		}
		var v [3]int
		for i := range 3 {
			v[i], _ = strconv.Atoi(m[i+1])
		}
		ver := fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
		if slices.Compare(v[:], []int{minMajor, minMinor, minPatch}) < 0 {
			return Binary{}, rpc.Errorf(rpc.KindNotImplemented,
				"rclone %s is too old (need %d.%d or newer)", ver, minMajor, minMinor)
		}
		return Binary{Path: p, Version: ver}, nil
	}
	return Binary{}, rpc.Errorf(rpc.KindNotImplemented,
		"rclone was not found; install it or set OCTOD_RCLONE")
}
