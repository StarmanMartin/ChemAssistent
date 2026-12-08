package app

import "github.com/StarmanMartin/ChemAssistent/go/internal/agent"

// Chemotion is the conversation's chemotion_ tool catalog (nil: skill mode or no catalog). Stub of
// worker B2; the orchestrator deletes this file at the merge (worker A2 defines the real one).
func (c *Conversation) Chemotion() agent.ChemotionTools { return nil }
