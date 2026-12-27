// Package stand decides what a test that needs a test environment (deploy/rustfs,
// deploy/ftp, deploy/sftp) does when the environment is not there: it skips, and fails
// only in CI, where a stand that did not come up must not turn the suite
// green.
package stand

import (
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	S3   = "s3"
	FTP  = "ftp"
	SFTP = "sftp"
)

// SelectEnv lists, comma separated, the stands whose tests run (default: all).
// `make test-int-s3`, `make test-int-ftp` and `make test-int-sftp` set it.
const SelectEnv = "OCTO_TEST_STANDS"

// Require skips t when the stand is not selected, and when it is not
// reachable (probe returns an error) - unless the CI variable is set, then
// that fails the test. hint says how to start the stand.
func Require(t testing.TB, name, hint string, probe func() error) {
	t.Helper()
	if sel := os.Getenv(SelectEnv); sel != "" && !slices.Contains(strings.Split(sel, ","), name) {
		t.Skipf("%s stand not selected (%s=%s)", name, SelectEnv, sel)
	}
	err := probe()
	if err == nil {
		return
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("%s stand unreachable (%s): %v", name, hint, err)
	}
	t.Skipf("%s stand unreachable (%s): %v", name, hint, err)
}

// Dial reports the first of the TCP addresses that does not answer.
func Dial(addrs ...string) error {
	for _, addr := range addrs {
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			return fmt.Errorf("%s: %w", addr, err)
		}
		c.Close()
	}
	return nil
}
