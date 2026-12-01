package config

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore"
)

var (
	// SecretTTL: read the keyring again after this long even if config.json did
	// not change (secrets edited in Seahorse or the Credential Manager) ...
	SecretTTL = 300 * time.Second
	// SecretRetry: ... and after it failed to answer, at most this often.
	SecretRetry = 30 * time.Second
	// MainThreadKeyringWait is how long the UI thread waits for the keyring (it
	// may ask to be unlocked), see Options.MainThread.
	MainThreadKeyringWait = 3 * time.Second
)

// NotAnswered is the problem while the keyring has not answered yet.
const NotAnswered = "the system keyring has not answered yet (is it locked?)"

type secretsCache struct {
	stamp   Stamp
	at      time.Time
	err     string
	secrets map[string]string
}

// secretReader is one read of the keyring in its own goroutine; its result
// goes into the cache unless a save changed the cache meanwhile.
type secretReader struct {
	stamp   Stamp
	saves   int
	done    chan struct{}
	err     string
	secrets map[string]string
}

func (r *secretReader) finished() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

var (
	secretsMu sync.Mutex
	cache     *secretsCache
	reader    *secretReader
	// saves counts the saves that set or dropped the cache: a read that began
	// before one must not put its older secrets back.
	saves int
	// mainWait: how long a MainThread read waits for the keyring; negative = no limit.
	mainWait = time.Duration(-1)
)

// LimitMainThreadWait makes reads with Options.MainThread wait at most d for
// the keyring (GUI processes: their main loop must not hang while the keyring
// asks to be unlocked). MainThreadKeyringWait is the usual value.
func LimitMainThreadWait(d time.Duration) {
	secretsMu.Lock()
	mainWait = d
	secretsMu.Unlock()
}

// ResetForTest forgets the cached secrets, a running reader and the main-thread
// limit (tests; a reader still running keeps going but is not waited for).
func ResetForTest() {
	secretsMu.Lock()
	cache, reader, saves, mainWait = nil, nil, 0, time.Duration(-1)
	secretsMu.Unlock()
}

func newSecretReader(stamp Stamp) *secretReader {
	// called with secretsMu held
	r := &secretReader{stamp: stamp, saves: saves, done: make(chan struct{}), secrets: emptySecrets()}
	go r.run()
	return r
}

func emptySecrets() map[string]string {
	m := make(map[string]string, len(SecretKeys))
	for _, k := range SecretKeys {
		m[k] = ""
	}
	return m
}

func (r *secretReader) run() {
	func() {
		defer func() {
			// Also what is no keystore error (a bug): unrecorded, it would read
			// as "no secrets", and a save then deletes them.
			if p := recover(); p != nil {
				r.err = fmt.Sprint(p)
				slog.Error("Reading the keyring failed", "panic", p)
			}
		}()
		got, err := keystore.ReadAll(SecretKeys)
		if err != nil {
			r.err = err.Error()
			if r.err == "" {
				r.err = fmt.Sprintf("%T", err)
			}
			slog.Warn("Could not read the secrets from the keyring", "error", err)
			return
		}
		for k, v := range got {
			r.secrets[k] = v
		}
	}()
	secretsMu.Lock()
	if saves == r.saves {
		cache = &secretsCache{stamp: r.stamp, at: time.Now(), err: r.err, secrets: r.secrets}
	}
	secretsMu.Unlock()
	close(r.done)
}

func cacheValid(stamp Stamp) bool {
	// secretsMu held
	if cache == nil || cache.stamp != stamp {
		return false
	}
	limit := SecretTTL
	if cache.err != "" {
		limit = SecretRetry
	}
	return time.Since(cache.at) < limit
}

func copySecrets(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// keyringSecrets are the secrets in the keyring ("" for those it has none of)
// and why they are incomplete ("" when they are not): the read failed, or has
// not answered yet.
//
// LoadConfig runs for every snippet and in the job watcher, so they are read
// again only when config.json changed (SaveRawConfig rewrites it, also in
// other processes), after SecretTTL, or after a failure every SecretRetry (at
// once with retry). One goroutine reads; a mainThread caller waits for it at
// most the limit of LimitMainThreadWait, and not at all for a read it did not
// start. Until the read is done the last secrets serve on while config.json is
// unchanged (they are only getting old); after a change, or a failure, none do.
func keyringSecrets(retry, mainThread bool) (map[string]string, string) {
	secretsMu.Lock()
	stamp := FileStamp()
	c := cache
	if cacheValid(stamp) && !(retry && c.err != "") {
		defer secretsMu.Unlock()
		return copySecrets(c.secrets), c.err
	}
	started := reader == nil || reader.finished()
	if started {
		reader = newSecretReader(stamp)
	}
	rd := reader
	var stale map[string]string
	if c != nil && c.stamp == stamp && c.err == "" {
		stale = c.secrets
	}
	limit := mainWait
	secretsMu.Unlock()

	if mainThread && limit >= 0 {
		if !started {
			limit = 0
		}
		timer := time.NewTimer(limit)
		select {
		case <-rd.done:
		case <-timer.C:
		}
		timer.Stop()
	} else {
		<-rd.done
	}
	if !rd.finished() {
		if stale != nil {
			return copySecrets(stale), ""
		}
		return emptySecrets(), NotAnswered
	}
	secretsMu.Lock()
	defer secretsMu.Unlock()
	// A save meanwhile cached what it wrote (newer than this read), or
	// dropped the cache (its file write failed).
	if cache != nil {
		return copySecrets(cache.secrets), cache.err
	}
	return copySecrets(rd.secrets), rd.err
}
