package jupyter

import (
	"context"
	"encoding/json"
)

// ConversationCopy is the notebook of the conversation itself (G10, T28): the app's own copy, put
// next to Notebook (analysis.ipynb) in the conversation's folder after every saved turn. The local
// file is authoritative; nothing is ever deleted on the server.
const ConversationCopy = "conversation.ipynb"

// PutConversation writes data (a conversation notebook) to <folder>/conversation.ipynb, creating the
// folder. The exchange sync neither uploads nor downloads this file.
func (b *Bridge) PutConversation(ctx context.Context, data []byte) error {
	if err := b.contents.EnsureDir(ctx, b.folder); err != nil {
		return err
	}
	return b.Client.WriteNotebook(ctx, b.folder+"/"+ConversationCopy, json.RawMessage(data))
}
