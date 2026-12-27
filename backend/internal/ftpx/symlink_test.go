package ftpx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/source"
)

// linkServer is how a fake FTP server shows symbolic links.
type linkServer struct {
	name string
	// mlsd: MLSD and MLST, else LIST only (vsftpd).
	mlsd bool
	// showLinks lists a link as a link (type=OS.unix=slink, "l..."), else
	// as what it points to.
	showLinks bool
	// linkSize gives a link listed or described as a folder the size of
	// the link (ProFTPD).
	linkSize bool
	// logicalPWD keeps the path CWD was given (ProFTPD with ShowSymlinks
	// off), else PWD is where it leads.
	logicalPWD bool
}

var linkServers = []linkServer{
	{name: "proftpd", mlsd: true, showLinks: true, linkSize: true},
	{name: "proftpd ShowSymlinks off", mlsd: true, linkSize: true, logicalPWD: true},
	{name: "vsftpd", showLinks: true},
	{name: "MLSD links as folders", mlsd: true},
	{name: "LIST links as folders"},
}

type fakeNode struct {
	dir  bool
	link string
	size int
}

// fakeFTP is an FTP server over a tree in memory, with symbolic links.
type fakeFTP struct {
	kind linkServer
	ln   net.Listener
	wg   sync.WaitGroup

	mu      sync.Mutex
	nodes   map[string]*fakeNode
	removed []string
}

func newFakeFTP(t *testing.T, kind linkServer, tree map[string]string) *fakeFTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeFTP{kind: kind, ln: ln, nodes: map[string]*fakeNode{"/": {dir: true}}}
	for p, what := range tree {
		s.add(p, what)
	}
	s.wg.Go(s.serve)
	t.Cleanup(func() {
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

// add makes p and its parents: what is "dir", "-> target" or the content of
// a file.
func (s *fakeFTP) add(p, what string) {
	for dir := path.Dir(p); dir != "/"; dir = path.Dir(dir) {
		if s.nodes[dir] == nil {
			s.nodes[dir] = &fakeNode{dir: true}
		}
	}
	switch {
	case what == "dir":
		s.nodes[p] = &fakeNode{dir: true}
	case strings.HasPrefix(what, "-> "):
		s.nodes[p] = &fakeNode{link: strings.TrimPrefix(what, "-> ")}
	default:
		s.nodes[p] = &fakeNode{size: len(what)}
	}
}

func (s *fakeFTP) exists(p string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nodes[p] != nil
}

// resolve is the node p leads to, through links but the last unless follow.
func (s *fakeFTP) resolve(p string, follow bool) (string, *fakeNode) {
	parts := strings.Split(strings.Trim(path.Clean(p), "/"), "/")
	at := "/"
	for hops := 0; len(parts) > 0 && hops < 40; {
		name := parts[0]
		parts = parts[1:]
		if name == "" {
			continue
		}
		next := path.Join(at, name)
		n := s.nodes[next]
		if n == nil {
			return next, nil
		}
		if n.link != "" && (follow || len(parts) > 0) {
			hops++
			target := n.link
			if !path.IsAbs(target) {
				target = path.Join(at, target)
			}
			parts = append(strings.Split(strings.Trim(target, "/"), "/"), parts...)
			at = "/"
			continue
		}
		at = next
	}
	return at, s.nodes[at]
}

func (s *fakeFTP) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Go(func() { s.session(c) })
	}
}

func (s *fakeFTP) session(c net.Conn) {
	defer c.Close()
	reply := func(format string, args ...any) { fmt.Fprintf(c, format+"\r\n", args...) }
	cwd := "/"
	var data net.Listener
	defer func() {
		if data != nil {
			_ = data.Close()
		}
	}()
	transfer := func(lines []string) {
		if data == nil {
			reply("425 no data connection")
			return
		}
		if tl, ok := data.(*net.TCPListener); ok {
			_ = tl.SetDeadline(time.Now().Add(5 * time.Second))
		}
		dc, err := data.Accept()
		_ = data.Close()
		data = nil
		if err != nil {
			reply("425 %v", err)
			return
		}
		reply("150 here it comes")
		for _, l := range lines {
			fmt.Fprintf(dc, "%s\r\n", l)
		}
		_ = dc.Close()
		reply("226 done")
	}
	reply("220 fake")
	lines := bufio.NewScanner(c)
	for lines.Scan() {
		cmd, arg, _ := strings.Cut(lines.Text(), " ")
		abs := arg
		if !path.IsAbs(abs) {
			abs = path.Join(cwd, arg)
		}
		s.mu.Lock()
		switch strings.ToUpper(cmd) {
		case "USER":
			reply("331 password")
		case "PASS":
			reply("230 in")
		case "FEAT":
			if s.kind.mlsd {
				reply("211-Features:\r\n MLST type*;size*;modify*;\r\n UTF8\r\n211 End")
			} else {
				reply("211-Features:\r\n UTF8\r\n211 End")
			}
		case "TYPE", "OPTS", "NOOP":
			reply("200 ok")
		case "PWD":
			reply(`257 "%s" is the current directory`, strings.ReplaceAll(cwd, `"`, `""`))
		case "CWD":
			phys, n := s.resolve(abs, true)
			switch {
			case n == nil || !n.dir:
				reply("550 no such folder")
			case s.kind.logicalPWD:
				cwd = path.Clean(abs)
				reply("250 ok")
			default:
				cwd = phys
				reply("250 ok")
			}
		case "EPSV":
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				reply("425 %v", err)
				break
			}
			data = ln
			reply("229 Entering Extended Passive Mode (|||%d|)", ln.Addr().(*net.TCPAddr).Port)
		case "MLSD", "LIST":
			if strings.HasPrefix(arg, "-a") {
				arg = strings.TrimSpace(strings.TrimPrefix(arg, "-a"))
				abs = path.Join(cwd, arg)
				if path.IsAbs(arg) {
					abs = arg
				}
			}
			phys, n := s.resolve(abs, true)
			if n == nil || !n.dir {
				reply("550 no such folder")
				break
			}
			var out []string
			for p := range s.nodes {
				if p != "/" && path.Dir(p) == phys {
					out = append(out, s.line(p, cmd == "MLSD"))
				}
			}
			transfer(out)
		case "MLST":
			if !s.kind.mlsd {
				reply("500 unknown")
				break
			}
			if _, n := s.resolve(abs, true); n == nil {
				reply("550 not found")
				break
			}
			reply("250-Listing %s\r\n %s\r\n250 End", arg, s.facts(abs)+" "+abs)
		case "DELE":
			phys, n := s.resolve(abs, false)
			switch {
			case n == nil:
				reply("550 not found")
			case n.dir:
				reply("550 Is a directory")
			default:
				delete(s.nodes, phys)
				s.removed = append(s.removed, phys)
				reply("250 deleted")
			}
		case "RMD":
			phys, n := s.resolve(abs, false)
			if n == nil || !n.dir {
				reply("550 Not a directory")
				break
			}
			for p := range s.nodes {
				if path.Dir(p) == phys && p != "/" {
					reply("550 Directory not empty")
					n = nil
					break
				}
			}
			if n != nil {
				delete(s.nodes, phys)
				s.removed = append(s.removed, phys)
				reply("250 removed")
			}
		case "QUIT":
			reply("221 bye")
			s.mu.Unlock()
			return
		default:
			reply("502 not implemented")
		}
		s.mu.Unlock()
	}
}

// facts are the MLSD facts of p as the kind of server shows them.
func (s *fakeFTP) facts(p string) string {
	const modify = "modify=20260101120000;"
	_, n := s.resolve(p, false)
	if n.link != "" && s.kind.showLinks {
		return "type=OS.unix=slink:" + n.link + ";" + modify
	}
	_, target := s.resolve(p, true)
	switch {
	case target == nil:
		return "type=OS.unix=slink:" + n.link + ";" + modify
	case target.dir && n.link != "" && s.kind.linkSize:
		return fmt.Sprintf("type=dir;size=%d;%s", len(n.link), modify)
	case target.dir:
		return "type=dir;" + modify
	}
	return fmt.Sprintf("type=file;size=%d;%s", target.size, modify)
}

func (s *fakeFTP) line(p string, mlsd bool) string {
	name := path.Base(p)
	if mlsd {
		return s.facts(p) + " " + name
	}
	n := s.nodes[p]
	if n.link != "" && s.kind.showLinks {
		return fmt.Sprintf("lrwxrwxrwx 1 u g %d Jan 01 12:00 %s -> %s", len(n.link), name, n.link)
	}
	if _, target := s.resolve(p, true); target != nil && target.dir {
		return "drwxr-xr-x 1 u g 0 Jan 01 12:00 " + name
	} else if target != nil {
		return fmt.Sprintf("-rw-r--r-- 1 u g %d Jan 01 12:00 %s", target.size, name)
	}
	return fmt.Sprintf("lrwxrwxrwx 1 u g 1 Jan 01 12:00 %s -> %s", name, n.link)
}

// open is the files of a connection rooted in root of the server.
func (s *fakeFTP) open(t *testing.T, root string) *files {
	t.Helper()
	addr, ok := s.ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v", s.ln.Addr())
	}
	p := newPool(endpoint{
		settings: ftpkind.Settings{Host: "127.0.0.1", Port: addr.Port, User: "u", Root: root},
		password: creds.NewSecret("p"),
	})
	t.Cleanup(p.close)
	feat, base, err := p.probe(t.Context())
	if err != nil {
		t.Fatalf("probe() = %v", err)
	}
	return &files{pool: p, feat: feat, base: base}
}

// linkedTree is a folder with a link to a folder next to it and one to a
// folder outside the root of the connection (/srv).
var linkedTree = map[string]string{
	"/srv/old/own.txt":       "own",
	"/srv/old/sub/own.txt":   "own",
	"/srv/old/shared":        "-> ../shared",
	"/srv/old/sub/escape":    "-> /outside",
	"/srv/shared/keep.txt":   "keep",
	"/srv/shared/deep/a.txt": "keep",
	"/outside/secret.txt":    "secret",
}

var kept = []string{"/srv/shared/keep.txt", "/srv/shared/deep/a.txt", "/outside/secret.txt"}

func through(p string) bool {
	return strings.HasPrefix(p, "old/shared/") || strings.HasPrefix(p, "old/sub/escape/")
}

// Where the server names a link as such or gives it the size ProFTPD does,
// the walk lists it as a file; where nothing tells it from a folder but the
// working directory the server resolves, the walk stops at it.
func TestWalkDoesNotGoThroughLinks(t *testing.T) {
	for _, kind := range linkServers {
		t.Run(kind.name, func(t *testing.T) {
			srv := newFakeFTP(t, kind, linkedTree)
			f := srv.open(t, "/srv")
			var walked []string
			hidden := !kind.showLinks && !kind.linkSize
			err := fsops.Walk(t.Context(), f, "old", func(e source.Entry) error {
				walked = append(walked, e.Path)
				if (e.Path == "old/shared" || e.Path == "old/sub/escape") && e.IsDir && !hidden {
					t.Errorf("Walk has the link %s as a folder", e.Path)
				}
				return nil
			})
			switch {
			case hidden && !errors.Is(err, source.ErrLinkedFolder):
				t.Errorf("Walk() = %v, want ErrLinkedFolder", err)
			case !hidden && err != nil:
				t.Errorf("Walk() = %v", err)
			case !hidden && !slices.Contains(walked, "old/shared"):
				t.Errorf("Walk() = %q, want the link old/shared among them", walked)
			}
			if i := slices.IndexFunc(walked, through); i >= 0 {
				t.Errorf("Walk went through a link to %s", walked[i])
			}

			objs := fsops.ObjectsOn(f)
			cv, ok := objs.(fsops.CopyView)
			if !ok {
				t.Fatalf("ObjectsOn() = %T, want a CopyView", objs)
			}
			err = cv.ListTree(t.Context(), "old/", func(page []source.Object) error {
				for _, o := range page {
					if through(o.Key) {
						t.Errorf("ListTree went through a link to %s", o.Key)
					}
				}
				return nil
			})
			if err != nil && !hidden {
				t.Errorf("ListTree() = %v", err)
			}
			err = fsops.Walk(t.Context(), f, "old/shared", func(e source.Entry) error {
				t.Errorf("Walk(old/shared) visits %s", e.Path)
				return nil
			})
			if !errors.Is(err, source.ErrLinkedFolder) {
				t.Errorf("Walk(old/shared) = %v, want ErrLinkedFolder", err)
			}
		})
	}
}

// A folder with links in it is deleted with the links, never with what they
// point to; where the server leaves no way to tell a link from a folder,
// nothing of the folder is deleted.
func TestDeleteFolderWithLinks(t *testing.T) {
	for _, kind := range linkServers {
		t.Run(kind.name, func(t *testing.T) {
			srv := newFakeFTP(t, kind, linkedTree)
			objs := fsops.ObjectsOn(srv.open(t, "/srv"))
			var done, total int
			res, err := objs.Delete(t.Context(), nil, []string{"old/"}, func(d, n int) { done, total = d, n })
			if err != nil {
				t.Fatalf("Delete() = %v", err)
			}
			for _, p := range kept {
				if !srv.exists(p) {
					t.Errorf("%s was deleted through a link", p)
				}
			}
			for _, p := range srv.removed {
				if !strings.HasPrefix(p, "/srv/old/") && p != "/srv/old" {
					t.Errorf("removed %s, outside the folder", p)
				}
			}
			if !kind.showLinks && !kind.linkSize {
				if len(res.Errors) != 1 || res.Errors[0].Detail != source.ProblemFolderLinked {
					t.Fatalf("Delete() = %+v, want the folder refused as %s", res, source.ProblemFolderLinked)
				}
				if len(srv.removed) != 0 {
					t.Errorf("removed %q of a folder whose deletion was refused", srv.removed)
				}
				return
			}
			if len(res.Errors) != 0 {
				t.Fatalf("Delete() = %+v", res)
			}
			if srv.exists("/srv/old") {
				t.Error("/srv/old is still there")
			}
			if res.Deleted != 4 || done != total || total != 4 {
				t.Errorf("deleted %d, progress %d of %d; want 4 of 4 (2 files, 2 links)", res.Deleted, done, total)
			}
		})
	}
}

// Deleting a link itself, as the folder the server shows it as, removes
// nothing it points to.
func TestRemoveAllOfLink(t *testing.T) {
	for _, kind := range linkServers {
		t.Run(kind.name, func(t *testing.T) {
			srv := newFakeFTP(t, kind, linkedTree)
			f := srv.open(t, "/srv")
			err := fsops.RemoveAll(t.Context(), f, "old/shared", nil)
			if err != nil && !errors.Is(err, source.ErrLinkedFolder) {
				t.Errorf("RemoveAll(old/shared) = %v, want nil or ErrLinkedFolder", err)
			}
			for _, p := range kept {
				if !srv.exists(p) {
					t.Errorf("%s was deleted through a link", p)
				}
			}
		})
	}
}

func TestDeleteNestedTree(t *testing.T) {
	for _, kind := range linkServers {
		t.Run(kind.name, func(t *testing.T) {
			srv := newFakeFTP(t, kind, map[string]string{
				"/home/u/t/1.txt":       "1",
				"/home/u/t/a/2.txt":     "22",
				"/home/u/t/a/b/3.txt":   "333",
				"/home/u/t/a/b/c/4.txt": "4444",
				"/home/u/t/empty":       "dir",
				"/home/u/keep.txt":      "k",
			})
			objs := fsops.ObjectsOn(srv.open(t, ""))
			res, err := objs.Delete(context.Background(), nil, []string{"home/u/t/"}, nil)
			if err != nil || len(res.Errors) != 0 || res.Deleted != 4 {
				t.Fatalf("Delete() = %+v, %v; want 4 files deleted", res, err)
			}
			if srv.exists("/home/u/t") || !srv.exists("/home/u/keep.txt") {
				t.Errorf("after Delete: t there %v, keep.txt there %v", srv.exists("/home/u/t"), srv.exists("/home/u/keep.txt"))
			}
		})
	}
}
