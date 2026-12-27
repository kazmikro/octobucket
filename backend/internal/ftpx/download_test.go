package ftpx

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jlaffaye/ftp"

	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/transfer"
)

type controlPipe struct{ net.Conn }

func (controlPipe) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 21} }

func retrSession(t *testing.T, data, reply string) *conn {
	t.Helper()
	client, peer := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	go func() {
		fmt.Fprint(peer, "220 ready\r\n")
		lines := bufio.NewScanner(peer)
		for lines.Scan() {
			switch strings.Fields(lines.Text())[0] {
			case "EPSV":
				fmt.Fprint(peer, "229 Extended Passive Mode (|||3141|)\r\n")
			case "RETR":
				fmt.Fprint(peer, "150 Opening data\r\n"+reply+"\r\n")
			case "QUIT":
				fmt.Fprint(peer, "221 Goodbye\r\n")
				return
			default:
				fmt.Fprint(peer, "500 Unsupported\r\n")
			}
		}
	}()
	sc, err := ftp.Dial("127.0.0.1:21", ftp.DialWithDialFunc(func(_, addr string) (net.Conn, error) {
		if strings.HasSuffix(addr, ":21") {
			return controlPipe{client}, nil
		}
		r, w := net.Pipe()
		go func() { defer w.Close(); io.WriteString(w, data) }()
		return r, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	return &conn{sc: sc, control: client}
}

type retrFiles struct {
	source.Files
	session *conn
}

func (f retrFiles) Stat(context.Context, string) (source.Entry, error) {
	return source.Entry{Size: 10}, nil
}
func (f retrFiles) Close() error { return nil }
func (f retrFiles) Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error) {
	resp, err := f.session.sc.RetrFrom(key, uint64(offset))
	if err != nil {
		return nil, err
	}
	p := newPool(endpoint{})
	if err := p.take(ctx); err != nil {
		return nil, err
	}
	return &reader{resp: resp, conn: f.session, pool: p, remaining: 10 - offset, stop: func() bool { return true }}, nil
}

func TestDownloadRequiresAllBytesAndFinalReply(t *testing.T) {
	for _, tc := range []struct {
		name, data, reply string
		want              transfer.State
	}{
		{"aborted after all bytes", "0123456789", "426 Transfer aborted", transfer.StateFailed},
		{"short success", "123", "226 Complete", transfer.StateFailed},
		{"complete", "0123456789", "226 Complete", transfer.StateDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := retrFiles{session: retrSession(t, tc.data, tc.reply)}
			done := make(chan transfer.View, 1)
			m := transfer.NewManager(func(_ string, value any) {
				v := value.(transfer.View)
				if v.Ended {
					done <- v
				}
			})
			defer m.Shutdown()
			root := t.TempDir()
			existing := filepath.Join(root, "file")
			if err := os.WriteFile(existing, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := m.Download(t.Context(), transfer.DownloadRequest{Folder: root, Key: "file", Open: func(context.Context) (source.Objects, error) { return fsops.ObjectsOn(f), nil }})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case v := <-done:
				if v.State != tc.want {
					t.Fatalf("transfer: %+v", v)
				}
				data, readErr := os.ReadFile(v.LocalPath)
				if tc.want == transfer.StateDone {
					if readErr != nil || string(data) != tc.data {
						t.Fatalf("published %q, %v", data, readErr)
					}
				} else if !os.IsNotExist(readErr) {
					t.Fatalf("published %q after failure: %v", data, readErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("transfer did not finish")
			}
			if original, err := os.ReadFile(existing); err != nil || string(original) != "original" {
				t.Fatalf("original: %q, %v", original, err)
			}
			if parts, _ := filepath.Glob(filepath.Join(root, "*.octopart")); len(parts) != 0 {
				t.Fatalf("left temporary files: %v", parts)
			}
		})
	}
}
