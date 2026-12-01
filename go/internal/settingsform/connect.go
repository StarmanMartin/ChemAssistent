package settingsform

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
)

// ConnectTimeout bounds the tests (Chemotion, JupyterLab).
const ConnectTimeout = 60 * time.Second

// TestChemotion is the settings' "Test connection": log in as the app does (the API token first, user and
// password as the fallback) and count the top-level collections. The text starts with "Connection OK" when
// it worked. Call it in a goroutine.
func TestChemotion(ctx context.Context, url, user, password, token string, verifyTLS bool) string {
	ctx, cancel := context.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	cli := eln.NewClient(url, verifyTLS)
	fail := func(err error) string {
		if eln.IsUnauthorized(err) {
			return "Connection OK, but the login failed: check the API token or user and password."
		}
		return fmt.Sprintf("Connection failed: %v", err)
	}
	if err := cli.Ping(ctx); err != nil {
		return fail(err)
	}
	if err := cli.DetectLine(ctx); err != nil {
		return fail(err)
	}
	usedToken := false
	if token != "" { // the token first; a refused one falls back to the password
		cli.SetToken(token)
		if ok, err := cli.TokenAccepted(ctx); err == nil && ok {
			usedToken = true
		} else {
			cli.ResetToken()
		}
	}
	if !usedToken {
		if user == "" || password == "" {
			if token != "" {
				return "Connection OK, but the login failed: check the API token or user and password."
			}
		}
		if err := cli.LoginPassword(ctx, user, password); err != nil {
			return fail(err)
		}
	}
	who := "as " + user
	if usedToken {
		who = "with the API token"
	}
	nodes, err := cli.Collections(ctx)
	if err != nil {
		return fmt.Sprintf("Connection OK: logged in %s.", who)
	}
	count := 0
	for _, n := range nodes {
		if n.ID != nil && n.Label != eln.AllLabel && !n.Shared {
			count++
		}
	}
	plural := "s"
	if count == 1 {
		plural = ""
	}
	return fmt.Sprintf("Connection OK: logged in %s, %d top-level collection%s.", who, count, plural)
}

// TestJupyter is "Test JupyterLab": the problem of the fields, else the server's description. Call it in
// a goroutine.
func TestJupyter(ctx context.Context, v *Values) string {
	if v.JupyterURL == "" {
		return "Set the JupyterLab URL first."
	}
	if problem := config.JupyterProblem(v.Merged(config.NewMap())); problem != "" {
		return problem
	}
	ctx, cancel := context.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	text, err := jupyter.NewClient(jupyter.Options{URL: v.JupyterURL, Token: v.JupyterToken,
		Password: v.JupyterPassword, VerifyTLS: v.JupyterVerifyTLS}).Test(ctx)
	if err != nil {
		if _, ok := err.(*jupyter.JupyterError); ok {
			return err.Error()
		}
		return "Connection failed: " + err.Error()
	}
	return text
}

// ModelsResult is what "Load models" found.
type ModelsResult struct {
	Models []string
	Error  string
}

// LoadModels is "Load models": GET /models of the agent's URL, the token from the field or the agent's
// environment variable. Call it in a goroutine.
func LoadModels(ctx context.Context, agentName string, f AgentFields) ModelsResult {
	if config.AgentKeysOf[agentName].URL == "" {
		return ModelsResult{}
	}
	if f.URL == "" {
		return ModelsResult{Error: "Set the API URL first."}
	}
	token := config.AgentToken(config.MapOf(config.AgentKeysOf[agentName].Token, f.Token), agentName)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	models, err := agent.ListModels(ctx, f.URL, token)
	if err != nil {
		return ModelsResult{Error: err.Error()}
	}
	return ModelsResult{Models: models}
}

// ModelsNote is the note after loading: the connection and the model count, or the error.
func ModelsNote(r ModelsResult, current string) string {
	switch {
	case r.Error != "":
		return r.Error + "\nYou can still type a model id."
	case len(r.Models) == 0:
		return "The API lists no models. You can still type a model id."
	}
	known := ""
	if current != "" {
		found := false
		for _, m := range r.Models {
			found = found || m == current
		}
		if !found {
			known = fmt.Sprintf(" “%s” is not among them.", current)
		}
	}
	return fmt.Sprintf("Connection OK: %d models.%s", len(r.Models), known)
}

// ServerVersion reads the ELN version of url (the version row). Call it in a goroutine.
func ServerVersion(ctx context.Context, url string, verifyTLS bool) (version string, errText string) {
	v, err := apiversions.ServerELNVersion(ctx, url, verifyTLS)
	if err != nil {
		return "", err.Error()
	}
	return v, ""
}

// URLUsable is the check before asking a server: http(s) and no spaces.
func URLUsable(url string) bool {
	lower := strings.ToLower(url)
	return (strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")) && !strings.Contains(url, " ")
}
