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

// Claude Code 的 cch 每次都变。渠道可能已拼入系统提示，只移除元数据所在行。
func withoutBillingHeader(text string) string {
	if !strings.Contains(text, anthropicBillingHeaderPrefix) {
		return text
	}
	var clean strings.Builder
	for line := range strings.SplitAfterSeq(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), anthropicBillingHeaderPrefix) {
			clean.WriteString(line)
		}
	}
	return clean.String()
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
