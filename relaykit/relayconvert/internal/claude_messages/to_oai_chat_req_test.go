package claudemessages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeChatCacheControlByUpstream(t *testing.T) {
	const marker = `{"type":"ephemeral","ttl":"5m"}`
	req := dto.ClaudeRequest{
		Model:    "claude-test",
		Metadata: []byte(`{"user_id":"user-123"}`),
		System:   []dto.ClaudeMediaMessage{{Type: "text", Text: lo.ToPtr("rules"), CacheControl: []byte(marker)}},
		Messages: []dto.ClaudeMessage{{Role: "user", Content: []dto.ClaudeMediaMessage{
			{Type: "text", Text: lo.ToPtr("hello"), CacheControl: []byte(marker)},
			{Type: "text", Text: lo.ToPtr("world")},
		}}},
	}
	for _, tc := range []struct {
		name, model  string
		router, keep bool
	}{
		{"plain Chat", "gpt-4o", false, false},
		{"Claude name alone", "anthropic/claude-sonnet-4", false, false},
		{"OpenRouter Qwen", "qwen/qwen3-coder-plus", true, true},
		{"OpenRouter Gemini", "google/gemini-2.5-pro", true, true},
		{"OpenRouter GPT", "openai/gpt-5.6", true, true},
		{"strict Chat", "glm-5.2", false, false},
		{"OpenRouter Claude", "anthropic/claude-sonnet-4", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: tc.model, Options: &convmeta.Options{OpenRouterDialect: tc.router}}
			got, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), req, meta)
			require.NoError(t, err)
			require.Len(t, got.Messages, 2)
			assert.Empty(t, got.PromptCacheKey)
			for i, text := range []string{"rules", "hello"} {
				parts := got.Messages[i].ParseContent()
				require.NotEmpty(t, parts)
				assert.Equal(t, text, parts[0].Text)
				if tc.keep {
					assert.JSONEq(t, marker, string(parts[0].CacheControl))
				} else {
					assert.Empty(t, parts[0].CacheControl)
				}
			}
			parts := got.Messages[1].ParseContent()
			require.Len(t, parts, 2)
			assert.Equal(t, "world", parts[1].Text)
			assert.Empty(t, parts[1].CacheControl)
		})
	}
}

func TestClaudeChatSkipsEmptyTextBlocks(t *testing.T) {
	req := dto.ClaudeRequest{
		Model: "claude-test",
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "text"}}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{
				{Type: "input_text", Text: lo.ToPtr("")},
				{Type: "text", Text: lo.ToPtr(" ")},
				{Type: "document", Source: &dto.ClaudeMessageSource{Type: "text", Data: ""}},
				{Type: "document", Source: &dto.ClaudeMessageSource{Type: "text", Data: "read me"}},
			}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{
				{Type: "text", Text: lo.ToPtr("")},
				{Type: "tool_use", Id: "tool_1", Name: "lookup", Input: map[string]any{}},
			}},
		},
	}
	got, err := ClaudeMessagesRequestToOpenAIChat(t.Context(), req, &convmeta.Values{})
	require.NoError(t, err)
	require.Len(t, got.Messages, 2)
	content, err := kitutil.Marshal(got.Messages[0].Content)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"type":"text","text":" "},{"type":"text","text":"read me"}]`, string(content))
	assert.Empty(t, got.Messages[1].ParseContent())
	calls := got.Messages[1].ParseToolCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, "tool_1", calls[0].ID)
}

func TestOpenRouterUnmarkedSystemKeepsString(t *testing.T) {
	meta := &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "qwen/qwen3-coder-plus", Options: &convmeta.Options{OpenRouterDialect: true}}
	req := dto.ClaudeRequest{Model: "qwen/qwen3-coder-plus", System: []dto.ClaudeMediaMessage{
		{Type: "text", Text: lo.ToPtr("one")}, {Type: "text", Text: lo.ToPtr(" two")},
	}}
	got, err := ClaudeMessagesRequestToOpenAIChat(t.Context(), req, meta)
	require.NoError(t, err)
	require.Len(t, got.Messages, 1)
	assert.Equal(t, "one two", got.Messages[0].Content)
}

func TestClaudeMessagesRequestToOpenAIChatToolResultContent(t *testing.T) {
	const imageData = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	const dataURL = "data:image/png;base64," + imageData
	imageBlock := dto.ClaudeMediaMessage{
		Type:   "image",
		Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "image/png", Data: imageData},
	}
	textBlock := func(text string) dto.ClaudeMediaMessage {
		return dto.ClaudeMediaMessage{Type: "text", Text: lo.ToPtr(text)}
	}

	tests := []struct {
		name        string
		content     any
		wantContent string
		wantImages  []string
	}{
		{
			name:        "string passes through",
			content:     "done",
			wantContent: "done",
		},
		{
			name:        "text and image keep text on tool message",
			content:     []dto.ClaudeMediaMessage{textBlock("screenshot taken"), imageBlock},
			wantContent: "screenshot taken",
			wantImages:  []string{dataURL},
		},
		{
			name:        "image only uses placeholder",
			content:     []dto.ClaudeMediaMessage{imageBlock},
			wantContent: "[image]",
			wantImages:  []string{dataURL},
		},
		{
			name: "url image source is forwarded as is",
			content: []dto.ClaudeMediaMessage{{
				Type:   "image",
				Source: &dto.ClaudeMessageSource{Type: "url", Url: "https://example.com/shot.png"},
			}},
			wantContent: "[image]",
			wantImages:  []string{"https://example.com/shot.png"},
		},
		{
			name:        "text blocks join with newline",
			content:     []dto.ClaudeMediaMessage{textBlock("first"), textBlock(""), textBlock("second")},
			wantContent: "first\nsecond",
		},
		{
			name:        "unknown block keeps whole array",
			content:     []dto.ClaudeMediaMessage{textBlock("see doc"), {Type: "document", Data: "opaque"}},
			wantContent: `[{"type":"text","text":"see doc"},{"type":"document","data":"opaque"}]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: lo.ToPtr(uint(64)),
				Messages: []dto.ClaudeMessage{
					{Role: "user", Content: "take a screenshot"},
					{Role: "assistant", Content: []dto.ClaudeMediaMessage{
						{Type: "tool_use", Id: "toolu_1", Name: "screenshot", Input: map[string]any{}},
					}},
					{Role: "user", Content: []dto.ClaudeMediaMessage{
						{Type: "tool_result", ToolUseId: "toolu_1", Content: tt.content},
						textBlock("what do you see?"),
					}},
				},
			}, &convmeta.Values{})
			require.NoError(t, err)

			require.Len(t, got.Messages, 4)
			tool := got.Messages[2]
			assert.Equal(t, "tool", tool.Role)
			assert.Equal(t, "toolu_1", tool.ToolCallId)
			if tt.wantImages == nil && tt.wantContent[0] == '[' {
				assert.JSONEq(t, tt.wantContent, tool.StringContent())
			} else {
				assert.Equal(t, tt.wantContent, tool.StringContent())
			}

			user := got.Messages[3]
			assert.Equal(t, "user", user.Role)
			parts := user.ParseContent()
			require.Len(t, parts, len(tt.wantImages)+1)
			for i, wantURL := range tt.wantImages {
				assert.Equal(t, dto.ContentTypeImageURL, parts[i].Type)
				require.NotNil(t, parts[i].GetImageMedia())
				assert.Equal(t, wantURL, parts[i].GetImageMedia().Url)
			}
			assert.Equal(t, dto.ContentTypeText, parts[len(parts)-1].Type)
			assert.Equal(t, "what do you see?", parts[len(parts)-1].Text)
		})
	}
}

func TestClaudeMessagesRequestToOpenAIChatKeepsParallelToolResultsContiguous(t *testing.T) {
	const dataURL = "data:image/png;base64,iVBORw0KGgo="
	got, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "screenshot and read the note"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{
				{Type: "text", Text: lo.ToPtr("Let me look.")},
				{Type: "tool_use", Id: "toolu_shot", Name: "screenshot", Input: map[string]any{}},
				{Type: "tool_use", Id: "toolu_read", Name: "read_file", Input: map[string]any{"path": "note.txt"}},
			}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_result", ToolUseId: "toolu_shot", Content: []dto.ClaudeMediaMessage{{
					Type:   "image",
					Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "image/png", Data: "iVBORw0KGgo="},
				}}},
				{Type: "tool_result", ToolUseId: "toolu_read", Content: "note contents"},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	roles := make([]string, 0, len(got.Messages))
	for _, message := range got.Messages {
		roles = append(roles, message.Role)
	}
	assert.Equal(t, []string{"user", "assistant", "tool", "tool", "user"}, roles)
	assert.Len(t, got.Messages[1].ParseToolCalls(), 2)
	assert.Equal(t, "[image]", got.Messages[2].StringContent())
	assert.Equal(t, "toolu_shot", got.Messages[2].ToolCallId)
	assert.Equal(t, "note contents", got.Messages[3].StringContent())
	assert.NotContains(t, got.Messages[2].StringContent()+got.Messages[3].StringContent(), "base64")

	parts := got.Messages[4].ParseContent()
	require.Len(t, parts, 1)
	assert.Equal(t, dto.ContentTypeImageURL, parts[0].Type)
	require.NotNil(t, parts[0].GetImageMedia())
	assert.Equal(t, dataURL, parts[0].GetImageMedia().Url)
}

func TestClaudeToOpenAIDropsBillingHeaderAndKeysSession(t *testing.T) {
	const header = "x-anthropic-billing-header: cc_version=2.1.132.002; cc_entrypoint=cli; cch=67b0f;"
	const userID = "user_abc_account_1_session_2"
	system := []dto.ClaudeMediaMessage{
		{Type: "text", Text: lo.ToPtr(header)},
		{Type: "text", Text: lo.ToPtr("You are Claude Code.")},
	}
	request := dto.ClaudeRequest{
		Model:    "gpt-5-codex",
		System:   system,
		Metadata: json.RawMessage(`{"user_id":"` + userID + `"}`),
		Messages: []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}

	chat, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), request, &convmeta.Values{})
	require.NoError(t, err)
	require.NotEmpty(t, chat.Messages)
	assert.Equal(t, "system", chat.Messages[0].Role)
	assert.Equal(t, "You are Claude Code.", chat.Messages[0].StringContent())
	assert.Empty(t, chat.PromptCacheKey, "chat upstreams may reject prompt_cache_key")

	responses, err := ClaudeMessagesRequestToOpenAIResponses(context.Background(), request, &convmeta.Values{})
	require.NoError(t, err)
	assert.JSONEq(t, `"You are Claude Code."`, string(responses.Instructions))
	sum := sha256.Sum256([]byte(userID))
	assert.JSONEq(t, `"`+hex.EncodeToString(sum[:])+`"`, string(responses.PromptCacheKey))
	explicit := request
	explicit.PromptCacheKey = lo.ToPtr("client-key")
	responses, err = ClaudeMessagesRequestToOpenAIResponses(t.Context(), explicit, &convmeta.Values{})
	require.NoError(t, err)
	assert.JSONEq(t, `"client-key"`, string(responses.PromptCacheKey))

	headerOnly := request
	headerOnly.System = system[:1]
	headerOnly.Metadata = nil
	chat, err = ClaudeMessagesRequestToOpenAIChat(context.Background(), headerOnly, &convmeta.Values{})
	require.NoError(t, err)
	for _, message := range chat.Messages {
		assert.NotEqual(t, "system", message.Role)
	}
	responses, err = ClaudeMessagesRequestToOpenAIResponses(context.Background(), headerOnly, &convmeta.Values{})
	require.NoError(t, err)
	assert.Empty(t, responses.Instructions)
	assert.Empty(t, responses.PromptCacheKey)
}

func TestClaudeBillingLinesPreserveSystemInstructions(t *testing.T) {
	const header = "x-anthropic-billing-header: cc_version=2.1; cch=abc;"
	for _, tc := range []struct{ system, want string }{
		{header, ""},
		{"  " + header + "\r\nKeep this.", "Keep this."},
		{"Channel prompt\n" + header + "\nKeep this.", "Channel prompt\nKeep this."},
		{"Explain " + header, "Explain " + header},
	} {
		req := dto.ClaudeRequest{Model: "gpt-5", System: tc.system, Messages: []dto.ClaudeMessage{{Role: "user", Content: header}}}
		chat, err := ClaudeMessagesRequestToOpenAIChat(t.Context(), req, &convmeta.Values{})
		require.NoError(t, err)
		responses, err := ClaudeMessagesRequestToOpenAIResponses(t.Context(), req, &convmeta.Values{})
		require.NoError(t, err)
		if tc.want == "" {
			assert.Len(t, chat.Messages, 1)
			assert.Empty(t, responses.Instructions)
		} else {
			require.Len(t, chat.Messages, 2)
			assert.Equal(t, tc.want, chat.Messages[0].StringContent())
			var instructions string
			require.NoError(t, kitutil.Unmarshal(responses.Instructions, &instructions))
			assert.Equal(t, tc.want, instructions)
		}
		assert.Equal(t, header, chat.Messages[len(chat.Messages)-1].StringContent())
	}

	control := json.RawMessage(`{"type":"ephemeral"}`)
	req := dto.ClaudeRequest{System: []dto.ClaudeMediaMessage{
		{Type: "text", Text: lo.ToPtr(header)},
		{Type: "text", Text: lo.ToPtr("Keep this."), CacheControl: control},
	}}
	chat, err := ClaudeMessagesRequestToOpenAIChat(t.Context(), req, &convmeta.Values{
		ChannelMetaAttached: true, UpstreamModelName: "anthropic/claude-3", Options: &convmeta.Options{OpenRouterDialect: true},
	})
	require.NoError(t, err)
	require.Len(t, chat.Messages, 1)
	parts := chat.Messages[0].ParseContent()
	require.Len(t, parts, 1)
	assert.Equal(t, "Keep this.", parts[0].Text)
	assert.JSONEq(t, string(control), string(parts[0].CacheControl))

	req.Model = "openai/gpt-5"
	responses, err := ClaudeMessagesRequestToOpenAIResponses(t.Context(), req, &convmeta.Values{
		ChannelMetaAttached: true, UpstreamModelName: req.Model, Options: &convmeta.Options{OpenRouterDialect: true},
	})
	require.NoError(t, err)
	assert.Empty(t, responses.Instructions)
	assert.JSONEq(t, `[{"role":"developer","content":[{"type":"input_text","text":"Keep this.","prompt_cache_breakpoint":{"mode":"explicit"}}]}]`, string(responses.Input))
}
