package claudemessages

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	sharedclaude "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/claude"
	"github.com/QuantumNous/new-api/relaykit/types"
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

type breakpointTarget uint8

const (
	noBreakpoints breakpointTarget = iota
	textBreakpoints
	nativeBreakpoints
)

func openAIBreakpoints(info convmeta.Meta, target types.RelayFormat) breakpointTarget {
	opts := convmeta.OptionsOf(info)
	// OpenRouter Chat accepts the original field. Responses uses only
	// prompt_cache_breakpoint on input_text for the same routed models.
	if opts.OpenRouterDialect && target == types.RelayFormatOpenAIResponses {
		return textBreakpoints
	}
	if opts.NativeOpenAI && dto.GetOpenAIChatCapabilities(convmeta.UpstreamModelName(info), "").SupportsPromptCacheBreakpoints {
		return nativeBreakpoints
	}
	return noBreakpoints
}

// Keep only the prefix boundary. Claude's 5m/1h do not map to OpenAI's
// 30m/12h. In particular a 1h hint must not opt a caller into a 12h write.
func (target breakpointTarget) marker(block dto.ClaudeMediaMessage) json.RawMessage {
	if target == noBreakpoints || len(block.CacheControl) == 0 {
		return nil
	}
	switch block.Type {
	case "image", "document":
		if target != nativeBreakpoints {
			return nil
		}
	case "text", "input_text", "":
		if block.GetText() == "" {
			return nil
		}
	case "tool_result":
	default:
		return nil
	}
	if sharedclaude.CacheControl(block.CacheControl, nil) == nil {
		return nil
	}
	return json.RawMessage(`{"mode":"explicit"}`)
}

func (target breakpointTarget) markedSystem(system []dto.ClaudeMediaMessage) bool {
	return target != noBreakpoints && slices.ContainsFunc(system, func(block dto.ClaudeMediaMessage) bool { return len(target.marker(block)) > 0 })
}
