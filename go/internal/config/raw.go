package config

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// Options of the readers (the zero value is what config.py does by default).
type Options struct {
	// NoSecrets: do not read the keyring (secrets=False, e.g. the hotkey).
	NoSecrets bool
	// Retry: read the keyring again after a failure just before (the settings' Save).
	Retry bool
	// MainThread: the caller is the UI thread; it waits for a read it started
	// at most LimitMainThreadWait, for one already running not at all.
	MainThread bool
	// KeyringOptional (LoadConfig only; keyring_required=False, headless): an
	// unreadable keyring leaves its secrets empty, CHEMOTION_PASSWORD and
	// KI_TOOLBOX_API_KEY may stand in.
	KeyringOptional bool
}

// RawConfig is what ReadRawConfig returns: the config, and in KeyringProblem
// why its secrets from the keyring are incomplete ("" when they are, or when
// none come from there): the keyring failed, or has not answered yet.
// LoadConfig says so then (not "set the password"), and a save would delete
// the secrets.
type RawConfig struct {
	*Map
	KeyringProblem string
}

// ReadRawConfig is the config file as a Map over Example()'s defaults, with
// the secrets from the keyring, without validation (for the settings app).
func ReadRawConfig(opt Options) *RawConfig {
	data := Example()
	file := readFile()
	for _, k := range file.keys {
		data.Set(k, file.vals[k])
	}
	raw := &RawConfig{Map: data}
	if !opt.NoSecrets && data.Value(SecretStoreKey) == KeyringMarker {
		values, problem := keyringSecrets(opt.Retry, opt.MainThread)
		raw.KeyringProblem = problem
		for _, key := range SecretKeys {
			// A value typed into config.json wins; MigrateSecrets moves it.
			if data.Str(key) == "" {
				data.Set(key, values[key])
			}
		}
	}
	if model := data.Str("ai_model"); strings.HasPrefix(model, "ki-toolbox/") {
		model = model[len("ki-toolbox/"):]
		if mapped, ok := LegacyModels[model]; ok {
			model = mapped
		}
		data.Set("ai_model", model)
	}
	return raw
}

// UsesKeyring is whether the user lets SaveRawConfig use the keyring (config
// key use_keyring; the settings write a bool, by hand it may be 0 or "false").
func UsesKeyring(data *Map) bool {
	v, ok := data.Get("use_keyring")
	if !ok {
		return true
	}
	if s, isStr := v.(string); isStr {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "false", "no", "off", "0":
			return false
		}
		return true
	}
	return truthy(v)
}

// StorageLocation is where SaveRawConfig puts the secrets as config.json says
// (for the settings and the installers).
func StorageLocation() string { return StorageLocationFor(UsesKeyring(readFile())) }

// StorageLocationFor is StorageLocation for a use_keyring value. It may probe
// the keyring (slow: call it from a goroutine).
func StorageLocationFor(useKeyring bool) string {
	file := paths.ConfigFile()
	if !useKeyring {
		return file + " (the system keyring is switched off)"
	}
	if keystore.Available() {
		if paths.Windows {
			return "Windows Credential Manager"
		}
		return "system keyring"
	}
	return fmt.Sprintf("%s (no system keyring: %s)", file, keystore.Problem())
}

// SaveRawConfig writes config.json; with a system keyring the secrets go there
// instead (if storing one fails, all of them stay in the file). With use_keyring
// off they go into the file and leave the keyring. It errors, also when another
// save holds the lock longer than SaveLockWait.
func SaveRawConfig(data *Map) error {
	_, err := save(data, nil)
	return err
}

// SaveRawConfigIf is SaveRawConfig that writes nothing, and returns false, if
// config.json changed since stamp (a FileStamp) was taken.
func SaveRawConfigIf(data *Map, stamp Stamp) (bool, error) { return save(data, &stamp) }

func save(in *Map, ifStamp *Stamp) (bool, error) {
	release, err := saveLock()
	if err != nil {
		return false, err
	}
	defer release()
	if ifStamp != nil && FileStamp() != *ifStamp {
		return false, nil
	}
	data := in.Clone()
	data.Delete(SecretStoreKey)
	secrets := make(map[string]string, len(SecretKeys))
	for _, key := range SecretKeys {
		secrets[key] = data.Str(key)
	}
	inKeyring := false
	if !UsesKeyring(data) {
		// Every time, not only with the marker in config.json: a save that
		// failed halfway left some there without it.
		if keystore.Available() {
			forgetKeyringSecrets()
		}
	} else if keystore.Available() {
		secretsMu.Lock()
		// What the keyring holds, as far as known: an unchanged secret needs no
		// write (a D-Bus call each, and an unlock prompt while the keyring is locked).
		var known map[string]string
		if cache != nil && cache.stamp == FileStamp() && cache.err == "" {
			known = cache.secrets
		}
		secretsMu.Unlock()
		var werr error
		for _, key := range SecretKeys {
			if known != nil && known[key] == secrets[key] {
				continue
			}
			if werr = keystore.Write(key, secrets[key], "ChemAssistent: "+SecretLabels[key]); werr != nil {
				break
			}
		}
		if werr != nil {
			slog.Warn("Could not store the secrets in the keyring, keeping them in config.json", "file", paths.ConfigFile(), "error", werr)
		} else {
			for _, key := range SecretKeys {
				data.Set(key, "")
			}
			data.Set(SecretStoreKey, KeyringMarker)
			inKeyring = true
		}
	}
	secretsMu.Lock()
	defer secretsMu.Unlock()
	saves++ // a read that began before now must not set the cache
	if err := WritePrivateJSON(paths.ConfigFile(), data); err != nil {
		cache = nil // the keyring may have changed already
		return false, err
	}
	if inKeyring {
		cache = &secretsCache{stamp: FileStamp(), at: time.Now(), secrets: secrets}
	} else {
		cache = nil
	}
	return true, nil
}

// forgetKeyringSecrets deletes the secrets from the keyring (the user switched it off).
func forgetKeyringSecrets() {
	for _, key := range SecretKeys {
		if err := keystore.Delete(key); err != nil {
			slog.Warn("Could not delete the secrets from the keyring", "error", err)
			return
		}
	}
}

// ValueError is what Python raises as ValueError: a message for the user.
type ValueError struct{ Msg string }

func (e *ValueError) Error() string { return e.Msg }

// SaveSetting changes one non-secret key of the saved config (a UI choice like
// explorer_types or dock_layout) in place: config.json is read and written
// under the save lock, so a concurrent save of another process is not undone,
// and the keyring is not touched (its secrets do not change: no read, no
// unlock prompt). It returns a *ValueError for a key that SaveRawConfig must
// save, and an error (also after SaveLockWait) when the file cannot be written.
func SaveSetting(key string, value any) error {
	if IsSecretKey(key) || key == SecretStoreKey || key == "use_keyring" {
		return &ValueError{fmt.Sprintf("%s is saved with the other settings (SaveRawConfig)", key)}
	}
	_ = EnsureExampleConfig()
	release, err := saveLock()
	if err != nil {
		return err
	}
	defer release()
	old := FileStamp()
	data, err := readFileChecked()
	if err != nil { // writing would replace config.json with this one key
		return err
	}
	data.Set(key, value)
	secretsMu.Lock()
	defer secretsMu.Unlock()
	if err := WritePrivateJSON(paths.ConfigFile(), data); err != nil {
		return err
	}
	// The keyring holds what it held: the cached secrets stay valid.
	if cache != nil && cache.stamp == old {
		cache.stamp = FileStamp()
	}
	return nil
}

// MigrateSecrets moves secrets that config.json holds in plain text into the
// keyring; it returns true when it did.
func MigrateSecrets() bool {
	_ = EnsureExampleConfig()
	// Reading the keyring may wait for an unlock: a save in the settings
	// meanwhile must not be overwritten with this older state.
	stamp := FileStamp()
	file := readFile()
	any := false
	for _, key := range SecretKeys {
		if file.Str(key) != "" {
			any = true
		}
	}
	if !any || !UsesKeyring(file) || !keystore.Available() {
		return false
	}
	data := ReadRawConfig(Options{})
	if data.KeyringProblem != "" { // the secrets already in the keyring are unknown
		return false
	}
	ok, err := SaveRawConfigIf(data.Map, stamp)
	if err != nil || !ok {
		return false
	}
	return readFile().Value(SecretStoreKey) == KeyringMarker
}
