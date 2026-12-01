//go:build linux

package keystore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName      = "org.freedesktop.secrets"
	servicePath  = "/org/freedesktop/secrets"
	serviceIface = "org.freedesktop.Secret.Service"
	collIface    = "org.freedesktop.Secret.Collection"
	itemIface    = "org.freedesktop.Secret.Item"
	promptIface  = "org.freedesktop.Secret.Prompt"
	propsGet     = "org.freedesktop.DBus.Properties.Get"
	noPrompt     = dbus.ObjectPath("/")
	contentType  = "text/plain; charset=utf8" // what libsecret stores
)

// secret is the D-Bus struct (oayays).
type secret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

// SecretService is the freedesktop Secret Service over D-Bus (SecretService
// in keystore.py, which uses libsecret). Its session is encrypted (DH + AES
// like libsecret's) unless the service refuses that: then it is "plain", the
// secrets travel unencrypted over the user's own session bus.
type SecretService struct {
	conn    *dbus.Conn
	session dbus.ObjectPath
	key     []byte // AES key of the session; nil = plain
	// DefaultPath is the object path of the default keyring + "/": Write
	// stores there and ReadAll prefers its items over copies in another keyring.
	DefaultPath string
	defaultColl dbus.ObjectPath
}

func openSystem() (Backend, error) { return OpenSecretService(false) }

// OpenSecretService connects to the session bus, opens a session and finds the
// default keyring. It fails when the Secret Service has no default keyring
// (a bare gnome-keyring-daemon, as under WSL, answers lookups with nothing and
// fails stores after ~15 s). forcePlain skips the encrypted session.
func OpenSecretService(forcePlain bool) (*SecretService, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ProbeTimeout)
	defer cancel()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, Errorf("no session bus: %v", err)
	}
	s := &SecretService{conn: conn}
	if err := s.openSession(ctx, forcePlain); err != nil {
		conn.Close()
		return nil, err
	}
	var coll dbus.ObjectPath
	if err := s.svc().CallWithContext(ctx, serviceIface+".ReadAlias", 0, "default").Store(&coll); err != nil {
		conn.Close()
		return nil, Errorf("the Secret Service did not name its default keyring: %s", describe(ctx, err, ProbeTimeout))
	}
	if coll == "" || coll == noPrompt {
		conn.Close()
		return nil, Errorf("the Secret Service has no default keyring")
	}
	s.defaultColl = coll
	s.DefaultPath = string(coll) + "/"
	return s, nil
}

// openSession negotiates the encrypted session; only when the service refuses
// the algorithm does it fall back to a plain one.
func (s *SecretService) openSession(ctx context.Context, forcePlain bool) error {
	if !forcePlain {
		pair, err := newDHKeyPair()
		if err != nil {
			return Errorf("could not make a session key: %v", err)
		}
		var out dbus.Variant
		var path dbus.ObjectPath
		err = s.svc().CallWithContext(ctx, serviceIface+".OpenSession", 0, dhAlgorithm, dbus.MakeVariant(pair.Public)).Store(&out, &path)
		if err == nil {
			serverPublic, ok := out.Value().([]byte)
			if !ok {
				return Errorf("the Secret Service sent an unexpected session answer")
			}
			key, kerr := pair.sessionKey(serverPublic)
			if kerr != nil {
				return Errorf("%v", kerr)
			}
			s.session, s.key = path, key
			return nil
		}
		if ctx.Err() != nil {
			return Errorf("the Secret Service did not open a session: %s", describe(ctx, err, ProbeTimeout))
		}
		// Refused (org.freedesktop.DBus.Error.NotSupported / InvalidArgs): plain.
	}
	var out dbus.Variant
	if err := s.svc().CallWithContext(ctx, serviceIface+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&out, &s.session); err != nil {
		return Errorf("the Secret Service did not open a session: %s", describe(ctx, err, ProbeTimeout))
	}
	s.key = nil
	return nil
}

// Encrypted reports whether the session is encrypted.
func (s *SecretService) Encrypted() bool { return s.key != nil }

// Name implements Backend.
func (s *SecretService) Name() string {
	if s.key != nil {
		return "Secret Service (encrypted session)"
	}
	return "Secret Service (plain session)"
}

// Close closes the D-Bus connection.
func (s *SecretService) Close() error { return s.conn.Close() }

func describe(ctx context.Context, err error, limit time.Duration) string {
	if ctx.Err() != nil {
		return fmt.Sprintf("the keyring did not answer within %g s", limit.Seconds())
	}
	return err.Error()
}

func (s *SecretService) svc() dbus.BusObject { return s.conn.Object(busName, servicePath) }

func schemaAttrs(extra map[string]string) map[string]string {
	attrs := map[string]string{"xdg:schema": Schema}
	for k, v := range extra {
		attrs[k] = v
	}
	return attrs
}

// prompt runs a prompt object and waits for Completed. It reports dismissed when
// the user dismissed it, or when no prompt UI could be shown (no display).
func (s *SecretService) prompt(ctx context.Context, p dbus.ObjectPath) (dismissed bool, err error) {
	if p == noPrompt || p == "" {
		return false, nil
	}
	ch := make(chan *dbus.Signal, 8)
	s.conn.Signal(ch)
	defer s.conn.RemoveSignal(ch)
	match := []dbus.MatchOption{dbus.WithMatchObjectPath(p), dbus.WithMatchInterface(promptIface), dbus.WithMatchMember("Completed")}
	if err := s.conn.AddMatchSignalContext(ctx, match...); err != nil {
		return true, err
	}
	defer s.conn.RemoveMatchSignalContext(context.Background(), match...)
	obj := s.conn.Object(busName, p)
	if err := obj.CallWithContext(ctx, promptIface+".Prompt", 0, "").Err; err != nil {
		// Without a display gcr-prompter cannot open: the same as a dismissed prompt.
		return true, nil
	}
	for {
		select {
		case sig := <-ch:
			if sig.Path != p || sig.Name != promptIface+".Completed" || len(sig.Body) == 0 {
				continue
			}
			d, _ := sig.Body[0].(bool)
			return d, nil
		case <-ctx.Done():
			// Bounded too: a Secret Service that hangs must not block this call for good.
			dismiss, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			obj.CallWithContext(dismiss, promptIface+".Dismiss", 0)
			cancel()
			return true, Errorf("the keyring did not answer within %g s", Timeout.Seconds())
		}
	}
}

// unlock tries to unlock objects (an unlock prompt may appear) and returns the unlocked ones.
func (s *SecretService) unlock(ctx context.Context, objs []dbus.ObjectPath) ([]dbus.ObjectPath, error) {
	var unlocked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := s.svc().CallWithContext(ctx, serviceIface+".Unlock", 0, objs).Store(&unlocked, &prompt); err != nil {
		return nil, Errorf("%s", describe(ctx, err, Timeout))
	}
	if prompt != noPrompt {
		dismissed, err := s.prompt(ctx, prompt)
		if err != nil {
			return nil, err
		}
		if dismissed {
			return unlocked, nil
		}
		// Completed: ask again for the unlocked paths.
		var again []dbus.ObjectPath
		var p2 dbus.ObjectPath
		if err := s.svc().CallWithContext(ctx, serviceIface+".Unlock", 0, objs).Store(&again, &p2); err != nil {
			return nil, Errorf("%s", describe(ctx, err, Timeout))
		}
		unlocked = again
	}
	return unlocked, nil
}

func (s *SecretService) search(ctx context.Context, attrs map[string]string) (unlocked, locked []dbus.ObjectPath, err error) {
	if err = s.svc().CallWithContext(ctx, serviceIface+".SearchItems", 0, attrs).Store(&unlocked, &locked); err != nil {
		return nil, nil, Errorf("%s", describe(ctx, err, Timeout))
	}
	return
}

func (s *SecretService) itemProp(ctx context.Context, item dbus.ObjectPath, name string, out any) error {
	var v dbus.Variant
	if err := s.conn.Object(busName, item).CallWithContext(ctx, propsGet, 0, itemIface, name).Store(&v); err != nil {
		return err
	}
	return v.Store(out)
}

func (s *SecretService) getSecrets(ctx context.Context, items []dbus.ObjectPath) (map[dbus.ObjectPath]secret, error) {
	if len(items) == 0 {
		return nil, nil
	}
	var out map[dbus.ObjectPath]secret
	if err := s.svc().CallWithContext(ctx, serviceIface+".GetSecrets", 0, items, s.session).Store(&out); err != nil {
		return nil, Errorf("%s", describe(ctx, err, Timeout))
	}
	return out, nil
}

// plainValue decrypts a secret of this session.
func (s *SecretService) plainValue(sec secret) (string, error) {
	if s.key == nil {
		return string(sec.Value), nil
	}
	b, err := decryptSecret(s.key, sec.Parameters, sec.Value)
	if err != nil {
		return "", Errorf("could not decrypt a secret: %v", err)
	}
	return string(b), nil
}

// Read is the secret of one key ("" if none); a locked keyring is unlocked first.
func (s *SecretService) Read(key string) (string, error) {
	all, err := s.ReadAll([]string{key})
	if err != nil {
		return "", err
	}
	return all[key], nil
}

// ReadAll is one search for every item of the schema (and at most one unlock
// prompt), across all keyrings. Of several copies of a key the one in the
// default keyring counts, else the newest. A key found only locked gives a
// "still locked" error (a dismissed unlock prompt must not read as "no secrets").
func (s *SecretService) ReadAll(keys []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	unlocked, locked, err := s.search(ctx, schemaAttrs(nil))
	if err != nil {
		return nil, err
	}
	if len(locked) > 0 {
		more, err := s.unlock(ctx, locked)
		if err != nil {
			return nil, err
		}
		unlocked = append(unlocked, more...)
	}
	secrets, err := s.getSecrets(ctx, unlocked)
	if err != nil {
		return nil, err
	}
	var items []foundItem
	got := map[dbus.ObjectPath]bool{}
	for _, item := range unlocked {
		var attrs map[string]string
		if err := s.itemProp(ctx, item, "Attributes", &attrs); err != nil {
			return nil, Errorf("%s", describe(ctx, err, Timeout))
		}
		key := attrs["key"]
		if !want[key] {
			continue
		}
		sec, ok := secrets[item]
		if !ok {
			continue
		}
		got[item] = true
		value, err := s.plainValue(sec)
		if err != nil {
			return nil, err
		}
		var modified uint64
		_ = s.itemProp(ctx, item, "Modified", &modified)
		items = append(items, foundItem{key: key, value: value, inDefault: strings.HasPrefix(string(item), s.DefaultPath), modified: modified})
	}
	// Items that stayed locked (the unlock prompt was dismissed).
	for _, item := range locked {
		if got[item] {
			continue
		}
		var attrs map[string]string
		if err := s.itemProp(ctx, item, "Attributes", &attrs); err != nil {
			continue
		}
		if key := attrs["key"]; want[key] {
			items = append(items, foundItem{key: key, locked: true})
		}
	}
	return chooseSecrets(items)
}

// foundItem is one item of the search: its key, secret (not for a locked
// item), whether it is in the default keyring and when it was modified.
type foundItem struct {
	key       string
	value     string
	locked    bool
	inDefault bool
	modified  uint64
}

// chooseSecrets picks one value per key: of several copies the one in the
// default keyring counts, else the newest. A dismissed unlock prompt is no
// error for the Secret Service (the items come back locked, without secrets),
// and reading that as "no secrets" would let a save delete them: a key found
// only locked is an error (a locked copy in another keyring does not count
// once the key was read).
func chooseSecrets(items []foundItem) (map[string]string, error) {
	found := map[string]foundItem{}
	lockedKeys := map[string]bool{}
	for _, e := range items {
		if e.locked {
			lockedKeys[e.key] = true
			continue
		}
		if cur, ok := found[e.key]; !ok || e.inDefault && !cur.inDefault || e.inDefault == cur.inDefault && e.modified > cur.modified {
			found[e.key] = e
		}
	}
	for key := range lockedKeys {
		if _, ok := found[key]; !ok {
			return nil, Errorf(StillLockedText)
		}
	}
	out := make(map[string]string, len(found))
	for k, e := range found {
		out[k] = e.value
	}
	return out, nil
}

// Write stores into the default keyring, replacing an item with the same key
// (password_store_sync with COLLECTION_DEFAULT). A locked keyring is unlocked first.
func (s *SecretService) Write(key, value, label string) error {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	coll := s.conn.Object(busName, s.defaultColl)
	if locked, err := s.collLocked(ctx); err == nil && locked {
		if _, err := s.unlock(ctx, []dbus.ObjectPath{s.defaultColl}); err != nil {
			return err
		}
		if still, err := s.collLocked(ctx); err == nil && still {
			return Errorf(StillLockedText)
		}
	}
	props := map[string]dbus.Variant{
		itemIface + ".Label":      dbus.MakeVariant(label),
		itemIface + ".Attributes": dbus.MakeVariant(schemaAttrs(map[string]string{"key": key})),
	}
	sec := secret{Session: s.session, Parameters: []byte{}, Value: []byte(value), ContentType: contentType}
	if s.key != nil {
		iv, ct, err := encryptSecret(s.key, []byte(value))
		if err != nil {
			return Errorf("could not encrypt %s: %v", key, err)
		}
		sec.Parameters, sec.Value = iv, ct
	}
	var item, prompt dbus.ObjectPath
	if err := coll.CallWithContext(ctx, collIface+".CreateItem", 0, props, sec, true).Store(&item, &prompt); err != nil {
		return Errorf("the keyring did not store %s: %s", key, describe(ctx, err, Timeout))
	}
	if prompt != noPrompt {
		if dismissed, err := s.prompt(ctx, prompt); err != nil {
			return err
		} else if dismissed {
			return Errorf("the keyring did not store %s", key)
		}
	}
	return nil
}

func (s *SecretService) collLocked(ctx context.Context) (bool, error) {
	var v dbus.Variant
	if err := s.conn.Object(busName, s.defaultColl).CallWithContext(ctx, propsGet, 0, collIface, "Locked").Store(&v); err != nil {
		return false, err
	}
	locked, _ := v.Value().(bool)
	return locked, nil
}

// Delete removes every item with the key (password_clear_sync), in any keyring.
func (s *SecretService) Delete(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	unlocked, locked, err := s.search(ctx, schemaAttrs(map[string]string{"key": key}))
	if err != nil {
		return err
	}
	if len(locked) > 0 {
		more, err := s.unlock(ctx, locked)
		if err != nil {
			return err
		}
		unlocked = append(unlocked, more...)
	}
	for _, item := range unlocked {
		var prompt dbus.ObjectPath
		if err := s.conn.Object(busName, item).CallWithContext(ctx, itemIface+".Delete", 0).Store(&prompt); err != nil {
			return Errorf("%s", describe(ctx, err, Timeout))
		}
		if _, err := s.prompt(ctx, prompt); err != nil {
			return err
		}
	}
	return nil
}

// Lock locks the default keyring (tests: the locked behaviour).
func (s *SecretService) Lock() error {
	var locked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	return s.svc().Call(serviceIface+".Lock", 0, []dbus.ObjectPath{s.defaultColl}).Store(&locked, &prompt)
}
