package claudemessages

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

const anthropicBillingHeaderPrefix = "x-anthropic-billing-header:"

// isAnthropicBillingHeader reports whether a system text block is the billing
// metadata Claude Code prepends to every request. Its cch value changes per
// request, so forwarding it to an OpenAI-format upstream breaks the implicit
// prompt-prefix cache at the first bytes of the prompt.
func isAnthropicBillingHeader(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), anthropicBillingHeaderPrefix)
}

// claudeSessionPromptCacheKey derives an OpenAI prompt_cache_key from the
// Claude metadata.user_id, which Claude Code keeps stable for a session. The
// value is hashed so the raw user identifier is not sent upstream and the key
// stays within the 64-character limit.
func claudeSessionPromptCacheKey(metadata json.RawMessage) string {
	if len(metadata) == 0 {
		return ""
	}
	var claudeMetadata dto.ClaudeMetadata
	if err := kitutil.Unmarshal(metadata, &claudeMetadata); err != nil {
		return ""
	}
	userID := strings.TrimSpace(claudeMetadata.UserId)
	if userID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(sum[:])
}
