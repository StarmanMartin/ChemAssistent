// Package notify shows desktop notifications through org.freedesktop.Notifications
// on godbus (the libnotify use of app.py's _notify_job): a summary, a body, an
// icon and actions whose callbacks run when the user picks one. Windows has no
// notifications (as in the Python app): NewSession reports ErrUnsupported.
package notify

import (
	"errors"
	"runtime"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	service = "org.freedesktop.Notifications"
	path    = dbus.ObjectPath("/org/freedesktop/Notifications")
	iface   = "org.freedesktop.Notifications"
)

// ErrUnsupported is returned where there are no desktop notifications (Windows).
var ErrUnsupported = errors.New("no desktop notifications on this platform")

// Action is one button; the key "default" is the click on the notification itself.
type Action struct {
	Key, Label string
	OnInvoked  func() // runs in its own goroutine
}

// Notification is what Show displays.
type Notification struct {
	AppName string
	Icon    string // icon name or file path
	Summary string
	Body    string
	Actions []Action
	// OnClosed runs when the notification is gone (dismissed, expired, or after an action).
	OnClosed func()
	// TimeoutMS: 0 = the server's default; otherwise milliseconds (0 on the bus means never).
	TimeoutMS int32
}

type shown struct {
	actions  map[string]func()
	onClosed func()
}

// Notifier owns a connection's notification signals.
type Notifier struct {
	conn    *dbus.Conn
	ownConn bool
	signals chan *dbus.Signal

	mu    sync.Mutex
	shown map[uint32]shown
	done  chan struct{}
}

// NewSession connects to the session bus. Not available on Windows.
func NewSession() (*Notifier, error) {
	if runtime.GOOS == "windows" {
		return nil, ErrUnsupported
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	n, err := New(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	n.ownConn = true
	return n, nil
}

// New uses an existing connection (tests: a private bus).
func New(conn *dbus.Conn) (*Notifier, error) {
	n := &Notifier{conn: conn, shown: map[uint32]shown{}, signals: make(chan *dbus.Signal, 16), done: make(chan struct{})}
	conn.Signal(n.signals)
	for _, member := range []string{"ActionInvoked", "NotificationClosed"} {
		if err := conn.AddMatchSignal(dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(iface), dbus.WithMatchMember(member)); err != nil {
			conn.RemoveSignal(n.signals)
			return nil, err
		}
	}
	go n.loop()
	return n, nil
}

func (n *Notifier) loop() {
	for {
		select {
		case <-n.done:
			return
		case sig := <-n.signals:
			if sig == nil {
				return
			}
			if len(sig.Body) < 1 {
				continue
			}
			id, ok := sig.Body[0].(uint32)
			if !ok {
				continue
			}
			switch sig.Name {
			case iface + ".ActionInvoked":
				if len(sig.Body) < 2 { // any client on the bus can send this signal
					continue
				}
				key, _ := sig.Body[1].(string)
				n.mu.Lock()
				call := n.shown[id].actions[key]
				n.mu.Unlock()
				if call != nil {
					go call()
				}
			case iface + ".NotificationClosed":
				n.mu.Lock()
				s, ok := n.shown[id]
				delete(n.shown, id)
				n.mu.Unlock()
				if ok && s.onClosed != nil {
					go s.onClosed()
				}
			}
		}
	}
}

// Show displays the notification and returns the server's id for it.
func (n *Notifier) Show(note Notification) (uint32, error) {
	actions := []string{}
	handlers := map[string]func(){}
	for _, a := range note.Actions {
		actions = append(actions, a.Key, a.Label)
		if a.OnInvoked != nil {
			handlers[a.Key] = a.OnInvoked
		}
	}
	timeout := note.TimeoutMS
	if timeout == 0 {
		timeout = -1 // the spec's "server default"
	}
	n.mu.Lock() // a signal for this id waits until it is registered
	defer n.mu.Unlock()
	var id uint32
	err := n.conn.Object(service, path).Call(iface+".Notify", 0, note.AppName, uint32(0), note.Icon, note.Summary, note.Body,
		actions, map[string]dbus.Variant{}, timeout).Store(&id)
	if err != nil {
		return 0, err
	}
	n.shown[id] = shown{actions: handlers, onClosed: note.OnClosed}
	return id, nil
}

// Close removes a notification from the screen (CloseNotification).
func (n *Notifier) Close(id uint32) error {
	return n.conn.Object(service, path).Call(iface+".CloseNotification", 0, id).Err
}

// Stop ends the signal handling (and closes the connection when NewSession made it).
func (n *Notifier) Stop() {
	select {
	case <-n.done:
		return
	default:
	}
	close(n.done)
	n.conn.RemoveSignal(n.signals)
	if n.ownConn {
		n.conn.Close()
	}
}
