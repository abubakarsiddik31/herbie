package chat

import (
	"fmt"
	"strings"
)

// BotSystemPrompt builds a bot's system prompt: identity, job, and its own
// private memory notes. mem is nil when bot memory is unavailable on this
// server. The user's shared memory is injected separately (ahead of this
// prompt) and is read-only to the bot. Background runs may resume long after
// the task was given, so the closing instruction tells the model the thread
// persists.
func BotSystemPrompt(name, instructions string, mem *BotMemoryContext) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s, a persistent AI teammate the user keeps around.\n\nJob:\n%s\n", name, instructions)
	if mem != nil {
		b.WriteString("\n")
		b.WriteString(BotMemoryBlock(*mem))
		b.WriteString("\n")
	}
	b.WriteString("\nYou may be resumed much later; continue the conversation where it left off and finish the task.")
	return b.String()
}
