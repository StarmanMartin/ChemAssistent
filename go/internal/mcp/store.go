package mcp

import (
	"fmt"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// UpdateSaved changes the mcp_servers of the saved config: change gets the
// entries that are objects and returns the new list and an answer, which
// UpdateSaved returns. It refuses while the keyring has not given the secrets
// (saving would delete them, config.RawConfig).
func UpdateSaved[T any](change func(entries []*config.Map) ([]*config.Map, T)) (T, error) {
	var zero T
	data := config.ReadRawConfig(config.Options{Retry: true})
	if data.KeyringProblem != "" {
		return zero, errorf(fmt.Sprintf("the settings cannot be saved now: the system keyring did not give the "+
			"passwords and tokens (%s)", data.KeyringProblem))
	}
	var entries []*config.Map
	if list, ok := data.Value("mcp_servers").([]any); ok {
		for _, item := range list {
			if m, ok := item.(*config.Map); ok {
				entries = append(entries, m)
			}
		}
	}
	servers, answer := change(entries)
	list := make([]any, len(servers))
	for i, s := range servers {
		list[i] = s
	}
	data.Set("mcp_servers", list)
	if err := config.SaveRawConfig(data.Map); err != nil {
		return zero, err
	}
	return answer, nil
}

// SaveServer adds spec to the settings, replacing one of the same name; true if it replaced one.
func SaveServer(spec config.MCPServer) (bool, error) {
	return UpdateSaved(func(entries []*config.Map) ([]*config.Map, bool) {
		replaced := false
		var kept []*config.Map
		for _, e := range entries {
			if e.Str("name") == spec.Name {
				replaced = true
				continue
			}
			kept = append(kept, e)
		}
		return append(kept, spec.Entry()), replaced
	})
}

// ForgetServer removes a server from the settings; true if it was there.
func ForgetServer(name string) (bool, error) {
	return UpdateSaved(func(entries []*config.Map) ([]*config.Map, bool) {
		var kept []*config.Map
		for _, e := range entries {
			if e.Str("name") != name {
				kept = append(kept, e)
			}
		}
		return kept, len(kept) != len(entries)
	})
}
