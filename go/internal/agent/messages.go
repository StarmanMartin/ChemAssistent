package agent

// Message helpers: ports of agent.py's message_text, image_label,
// image_placeholder, has_images, without_images, Agent.request_messages and
// Agent._prune_images, as pure functions on []Message.

import "strings"

const (
	// MaxInlineImages: page images the model sees at once (per tool round and
	// kept in the messages; older ones become a text note).
	MaxInlineImages = 4
	// ImagesNote is the first text part of the user message that carries
	// view_page's images.
	ImagesNote = "(Images requested with view_page, not typed by the user.)"
	// ImageGone is the default reason of an image placeholder.
	ImageGone = "call view_page again to see it"
	// NoImagesWhy is the reason after a server refused images.
	NoImagesWhy = "this model cannot see images"
)

// ImageRefusals are parts of an error message that mean the model takes no images.
var ImageRefusals = []string{"not a multimodal model", "does not support image", "image input",
	"images are not supported", "image_url", "vision is not supported", "does not support vision", "multimodal"}

// MessageText is the text of a message's content: a string, or the text parts
// of an OpenAI-style list (images are left out).
func MessageText(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	parts, ok := partList(content)
	if !ok {
		return ""
	}
	var texts []string
	for _, p := range parts {
		part := asMap(p)
		if part != nil && part["type"] == "text" {
			text := part["text"]
			if !truthy(text) {
				text = ""
			}
			texts = append(texts, pyStr(text))
		}
	}
	return strings.Join(texts, "\n")
}

// ImageLabel is "page 3 of /a/x.pdf (top)" / "/a/s.png" for a view_page image.
func ImageLabel(source Message) string {
	region := "full"
	if truthy(source["region"]) {
		region = pyStr(source["region"])
	}
	part := ""
	if region != "full" {
		part = " (" + region + ")"
	}
	page := ""
	if truthy(source["page"]) {
		page = "page " + pyStr(source["page"]) + " of "
	}
	return page + pyStr(source["path"]) + part
}

// ImagePlaceholder is the text part that replaces an image part no longer sent.
func ImagePlaceholder(source Message, why string) Message {
	return Message{"type": "text", "text": "[The image of " + ImageLabel(source) + " was shown here; " + why + ".]"}
}

func isImagePart(part any) bool {
	m := asMap(part)
	return m != nil && m["type"] == "image_url"
}

// HasImages reports whether any message carries an image part.
func HasImages(messages []Message) bool {
	for _, message := range messages {
		if parts, ok := partList(message["content"]); ok {
			for _, p := range parts {
				if isImagePart(p) {
					return true
				}
			}
		}
	}
	return false
}

// WithoutImages is messages with every image replaced by its placeholder, as
// plain text (the history: no base64 on disk; a model without vision). The
// originals are not changed. why "" means ImageGone.
func WithoutImages(messages []Message, why string) []Message {
	if why == "" {
		why = ImageGone
	}
	result := make([]Message, 0, len(messages))
	for _, message := range messages {
		if parts, ok := partList(message["content"]); ok {
			replaced := make([]any, len(parts))
			for i, p := range parts {
				if isImagePart(p) {
					replaced[i] = ImagePlaceholder(asMap(asMap(p)["_source"]), why)
				} else {
					replaced[i] = p
				}
			}
			copied := make(Message, len(message))
			for k, v := range message {
				copied[k] = v
			}
			copied["content"] = MessageText(replaced)
			message = copied
		}
		result = append(result, message)
	}
	return result
}

// RequestMessages are the messages as sent: without the images' private
// `_source`; a list content without images left becomes a string. The
// originals are not changed.
func RequestMessages(messages []Message) []Message {
	sent := make([]Message, 0, len(messages))
	for _, message := range messages {
		if parts, ok := partList(message["content"]); ok {
			copied := make(Message, len(message))
			for k, v := range message {
				copied[k] = v
			}
			if !HasImages([]Message{message}) {
				copied["content"] = MessageText(parts)
			} else {
				stripped := make([]any, len(parts))
				for i, p := range parts {
					if m := asMap(p); m != nil {
						c := make(Message, len(m))
						for k, v := range m {
							if k != "_source" {
								c[k] = v
							}
						}
						stripped[i] = c
					} else {
						stripped[i] = p
					}
				}
				copied["content"] = stripped
			}
			message = copied
		}
		sent = append(sent, message)
	}
	return sent
}

// PruneImages keeps only the newest MaxInlineImages images (none for a model
// without vision: vision is a pointer to false); older ones become a text
// note. It changes the messages in place, like the Python agent.
func PruneImages(messages []Message, vision *bool) {
	keep := MaxInlineImages
	if vision != nil && !*vision {
		keep = 0
	}
	for i := len(messages) - 1; i >= 0; i-- {
		switch parts := messages[i]["content"].(type) {
		case []any:
			for j := len(parts) - 1; j >= 0; j-- {
				if isImagePart(parts[j]) {
					if keep > 0 {
						keep--
					} else {
						parts[j] = ImagePlaceholder(asMap(asMap(parts[j])["_source"]), ImageGone)
					}
				}
			}
		case []Message:
			for j := len(parts) - 1; j >= 0; j-- {
				if isImagePart(parts[j]) {
					if keep > 0 {
						keep--
					} else {
						parts[j] = ImagePlaceholder(asMap(parts[j]["_source"]), ImageGone)
					}
				}
			}
		}
	}
}

// IsImageRefusal reports whether an error text means the model takes no images
// (Agent._images_refused's text test; the caller also needs HasImages).
func IsImageRefusal(text string) bool {
	text = strings.ToLower(text)
	for _, refusal := range ImageRefusals {
		if strings.Contains(text, refusal) {
			return true
		}
	}
	return false
}

// ImagesRefused: the server refused the request because the model takes no
// images (the error text names it and the messages hold images).
func ImagesRefused(err error, messages []Message) bool {
	return err != nil && HasImages(messages) && IsImageRefusal(err.Error())
}

// PendingImage is one image view_page queued for the round's images message.
type PendingImage struct {
	DataURL string
	Path    string
	Page    any // nil or the page number
	Region  string
}

// ImagesMessage is the one user message after a tool round's answers that
// carries view_page's images (a message between the answers would break the
// tool calls); nil without images.
func ImagesMessage(items []PendingImage) Message {
	if len(items) == 0 {
		return nil
	}
	parts := []any{Message{"type": "text", "text": ImagesNote}}
	for _, item := range items {
		var region any
		if item.Region != "" {
			region = item.Region
		}
		source := Message{"path": item.Path, "page": item.Page, "region": region}
		parts = append(parts,
			Message{"type": "text", "text": "The image of " + ImageLabel(source) + ":"},
			Message{"type": "image_url", "image_url": Message{"url": item.DataURL}, "_source": source})
	}
	return Message{"role": "user", "content": parts}
}

// CutNote ends a tool result that CutOldToolResults shortened.
const CutNote = "(shortened; the full output is in the conversation notebook)"

// CutKeepChars is how much of an old tool result stays (G19, D2).
const CutKeepChars = 300

// isUserTurn: a message the user typed (not the images view_page sends back as a user message).
func isUserTurn(m Message) bool {
	return m["role"] == "user" && !strings.HasPrefix(MessageText(m["content"]), ImagesNote)
}

// CutOldToolResults (G19, D2) returns msgs with the text of every tool result older than the last
// `turns` user turns cut to its first `keep` characters plus CutNote. A tool message keeps its role
// and tool_call_id, so the call/answer pairing stays intact; a result that is not longer than keep,
// and one already cut, stays as is. turns <= 0 returns msgs itself. msgs and the messages in it are
// never modified: a cut message is a copy.
func CutOldToolResults(msgs []Message, turns, keep int) []Message {
	if turns <= 0 {
		return msgs
	}
	boundary, seen := -1, 0 // index of the oldest user turn that stays complete
	for i := len(msgs) - 1; i >= 0; i-- {
		if isUserTurn(msgs[i]) {
			if seen++; seen == turns {
				boundary = i
				break
			}
		}
	}
	if boundary < 0 {
		return msgs
	}
	var out []Message
	for i := 0; i < boundary; i++ {
		m := msgs[i]
		text, ok := m["content"].(string)
		if m["role"] != "tool" || !ok || strings.HasSuffix(text, CutNote) {
			continue
		}
		runes := []rune(text)
		if len(runes) <= keep {
			continue
		}
		if out == nil {
			out = append([]Message(nil), msgs...)
		}
		copied := make(Message, len(m))
		for k, v := range m {
			copied[k] = v
		}
		copied["content"] = string(runes[:keep]) + "\n" + CutNote
		out[i] = copied
	}
	if out == nil {
		return msgs
	}
	return out
}
