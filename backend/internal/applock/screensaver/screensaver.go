// Package screensaver watches the desktop's screen lock: KDE (and other
// desktops implementing org.freedesktop.ScreenSaver) signal ActiveChanged on
// the session bus when the screen locks.
package screensaver

import (
	"github.com/godbus/dbus/v5"
)

const (
	iface  = "org.freedesktop.ScreenSaver"
	member = "ActiveChanged"
)

// Watcher calls onLock each time the screen locks, until Close.
type Watcher struct {
	conn *dbus.Conn
	done chan struct{}
}

// Watch starts watching; it fails when the session bus cannot be reached.
func Watch(onLock func()) (*Watcher, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	// KDE signals on both /ScreenSaver and /org/freedesktop/ScreenSaver: the
	// match is on the interface only, and a second lock is a no-op.
	if err := conn.AddMatchSignal(dbus.WithMatchInterface(iface), dbus.WithMatchMember(member)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	signals := make(chan *dbus.Signal, 1)
	conn.Signal(signals)
	w := &Watcher{conn: conn, done: make(chan struct{})}
	go func() {
		defer close(w.done)
		// The channel closes with the connection.
		for s := range signals {
			if active(s) {
				onLock()
			}
		}
	}()
	return w, nil
}

func active(s *dbus.Signal) bool {
	if s.Name != iface+"."+member || len(s.Body) != 1 {
		return false
	}
	on, ok := s.Body[0].(bool)
	return ok && on
}

// Close stops watching and waits for the watching goroutine to exit.
func (w *Watcher) Close() error {
	err := w.conn.Close()
	<-w.done
	return err
}
