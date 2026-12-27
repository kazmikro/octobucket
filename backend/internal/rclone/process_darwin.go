package rclone

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// macOS has no parent-death signal, so a guard keeps rclone from outliving the
// backend. The backend starts its own executable as `-rclone-guard`: the guard
// starts a watcher (`-rclone-watch <pid>`) and then execs rclone in its own
// process. rclone thus keeps the pid, pipes, signals and exit status the
// backend sees. The watcher holds the read end of a lifeline pipe whose write
// end only the backend has: when the backend ends, however it ends, the read
// end reports EOF and the watcher stops rclone. It exits when rclone does.
const (
	guardArg = "-rclone-guard"
	watchArg = "-rclone-watch"
	// lifelineFD is the lifeline's descriptor in the guard and the watcher
	// (the first of exec.Cmd.ExtraFiles).
	lifelineFD = 3
	// stopDelay matches the interrupt-then-kill delay of a canceled run.
	stopDelay = 5 * time.Second
)

var (
	lifelineOnce sync.Once
	lifelineRead *os.File
	// lifelineWrite is never written nor closed: the kernel closes it when the
	// backend exits. Keeping it referenced also keeps its finalizer from
	// closing it.
	lifelineWrite *os.File
	lifelineErr   error
)

// configureChild turns cancellation into SIGINT.
func configureChild(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
}

// startChild starts cmd through guard; with no guard (tests) rclone runs
// unguarded.
func startChild(cmd *exec.Cmd, guard string) error {
	if guard == "" {
		return cmd.Start()
	}
	r, err := lifeline()
	if err != nil {
		return fmt.Errorf("rclone lifeline: %w", err)
	}
	cmd.Args = append([]string{guard, guardArg, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = guard
	cmd.ExtraFiles = []*os.File{r}
	return cmd.Start()
}

func lifeline() (*os.File, error) {
	lifelineOnce.Do(func() {
		lifelineRead, lifelineWrite, lifelineErr = os.Pipe()
	})
	return lifelineRead, lifelineErr
}

// Helper runs the guard or the watcher when octod was started as one (args
// without the program name); ok is false for a normal start.
func Helper(args []string) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	var err error
	switch args[0] {
	case guardArg:
		err = runGuard(args[1:])
	case watchArg:
		err = runWatch(args[1:])
	default:
		return 0, false
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "octod %s: %v\n", args[0], err)
		return 1, true
	}
	return 0, true
}

// runGuard starts the watcher, waits until it watches this process, then
// becomes rclone (args: the rclone path and its arguments).
func runGuard(args []string) error {
	if len(args) == 0 {
		return errors.New("no rclone command")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	life := os.NewFile(lifelineFD, "lifeline")
	ready, readyW, err := os.Pipe()
	if err != nil {
		return err
	}
	// The watcher gets no stdin, stdout or stderr of rclone: holding them
	// open would keep the backend waiting for rclone's output to end.
	w := exec.Command(exe, watchArg, strconv.Itoa(os.Getpid()))
	w.Stdout = readyW
	w.ExtraFiles = []*os.File{life}
	w.Env = []string{}
	err = w.Start()
	readyW.Close()
	life.Close()
	if err != nil {
		return fmt.Errorf("start the watcher: %w", err)
	}
	var b [1]byte
	_, err = io.ReadFull(ready, b[:])
	ready.Close()
	if err != nil {
		return fmt.Errorf("the watcher did not start: %w", err)
	}
	// The watcher stays a child of rclone, which never waits for it; it ends
	// after rclone and is reaped by launchd then.
	return syscall.Exec(args[0], args, os.Environ())
}

// runWatch watches the process pid (args[0]) and the lifeline: when the
// lifeline ends, it interrupts pid, and kills it after stopDelay.
func runWatch(args []string) error {
	if len(args) != 1 {
		return errors.New("want the pid to watch")
	}
	pid, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	// The watcher must outlive a Ctrl-C to the terminal of a backend started
	// by hand; it ends with the process it watches.
	signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	var proc, life unix.Kevent_t
	unix.SetKevent(&proc, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	proc.Fflags = unix.NOTE_EXIT
	unix.SetKevent(&life, lifelineFD, unix.EVFILT_READ, unix.EV_ADD|unix.EV_ONESHOT)
	if _, err := unix.Kevent(kq, []unix.Kevent_t{proc, life}, nil, nil); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return nil
		}
		return err
	}
	if _, err := os.Stdout.Write([]byte{'\n'}); err != nil {
		return err
	}
	os.Stdout.Close()

	ev, err := waitEvent(kq, nil)
	if err != nil || ev.Filter == unix.EVFILT_PROC {
		return err
	}
	// Nothing is ever written to the lifeline: readable means EOF, the
	// backend is gone.
	if err := unix.Kill(pid, unix.SIGINT); err != nil {
		return nil
	}
	timeout := unix.NsecToTimespec(stopDelay.Nanoseconds())
	if ev, err := waitEvent(kq, &timeout); err != nil || ev.Filter == unix.EVFILT_PROC {
		return err
	}
	_ = unix.Kill(pid, unix.SIGKILL)
	return nil
}

// waitEvent returns the next event of kq; a zero event when timeout passes.
func waitEvent(kq int, timeout *unix.Timespec) (unix.Kevent_t, error) {
	events := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, nil, events, timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || n == 0 {
			return unix.Kevent_t{}, err
		}
		return events[0], nil
	}
}
