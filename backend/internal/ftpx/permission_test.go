package ftpx

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jlaffaye/ftp"

	"octobucket/backend/internal/source"
)

func TestReplaceDoesNotTransmitPayloadWithUnknownPermissions(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	go func() {
		fmt.Fprint(peer, "220 Ready\r\n")
		scanner := bufio.NewScanner(peer)
		for scanner.Scan() {
			switch strings.Fields(scanner.Text())[0] {
			case "EPSV":
				fmt.Fprint(peer, "229 Extended Passive Mode (|||3141|)\r\n")
			case "LIST":
				fmt.Fprint(peer, "150 Opening data\r\n226 Complete\r\n")
			case "QUIT":
				fmt.Fprint(peer, "221 Goodbye\r\n")
				return
			default:
				fmt.Fprint(peer, "500 Unexpected command\r\n")
			}
		}
	}()
	sc, err := ftp.Dial("127.0.0.1:21", ftp.DialWithDialFunc(func(_, addr string) (net.Conn, error) {
		if strings.HasSuffix(addr, ":21") {
			return controlPipe{client}, nil
		}
		r, w := net.Pipe()
		go func() { defer w.Close(); io.WriteString(w, "-rw------- 1 owner group 3 Jan 01 12:00 private\r\n") }()
		return r, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	p := newPool(endpoint{})
	p.feat = &features{}
	if err := p.take(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.put(&conn{sc: sc, control: client, usedAt: time.Now()}, true)
	defer p.close()
	f := files{pool: p, base: "/"}
	payload := strings.NewReader("private replacement")
	err = f.Write(t.Context(), "private", payload)
	if !errors.Is(err, source.ErrPermission) || payload.Len() != len("private replacement") {
		t.Fatalf("write = %v; %d unread bytes", err, payload.Len())
	}
}
