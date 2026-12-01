package agent

import (
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// ModelInfo says what the endpoint tells about a model: Vision is Open WebUI's
// info.meta.capabilities.vision, nil where the server does not say (OpenAI,
// Ollama, vLLM, Gemini).
type ModelInfo struct {
	Vision *bool
}

// ModelInfos are the chat models the endpoint offers (GET /models) by id.
// Models an Open WebUI marks as hidden, e.g. embeddings, are left out; the
// Gemini API's "models/" prefix too (its chat endpoint takes bare ids).
func ModelInfos(ctx context.Context, url, token string) (map[string]ModelInfo, error) {
	return (&Client{URL: url, Token: token}).ModelInfos(ctx)
}

// ListModels are the chat model ids the endpoint offers, sorted.
func ListModels(ctx context.Context, url, token string) ([]string, error) {
	return (&Client{URL: url, Token: token}).ListModels(ctx)
}

// ModelInfos is the package function for this client.
func (c *Client) ModelInfos(ctx context.Context) (map[string]ModelInfo, error) {
	reply, err := c.request(ctx, "/models", nil)
	if err != nil {
		return nil, err
	}
	defer reply.close()
	raw, err := io.ReadAll(reply.body)
	if err != nil {
		return nil, &AgentError{"The AI connection broke: " + reply.describe(err)}
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, &AgentError{strings.TrimRight(c.URL, "/") + "/models did not return JSON"}
	}
	models := map[string]ModelInfo{}
	list, _ := asMap(data)["data"].([]any)
	for _, entry := range list {
		item := asMap(entry)
		if item == nil || !truthy(item["id"]) {
			continue
		}
		meta := asMap(asMap(item["info"])["meta"])
		if truthy(meta["hidden"]) {
			continue
		}
		info := ModelInfo{}
		if vision, ok := asMap(meta["capabilities"])["vision"].(bool); ok {
			info.Vision = &vision
		}
		models[strings.TrimPrefix(pyStr(item["id"]), "models/")] = info
	}
	return models, nil
}

// ListModels is the package function for this client.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	infos, err := c.ModelInfos(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(infos))
	for id := range infos {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
