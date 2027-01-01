package codex

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRequestURLAlphaSearch(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeCodex,
			ChannelBaseUrl: "https://chatgpt.com",
		},
		RelayMode: relayconstant.RelayModeAlphaSearch,
	}

	url, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://chatgpt.com/backend-api/codex/alpha/search", url)
}

// The Codex backend rejects these fields, so the adaptor clears them rather
// than forwarding what the client sent.
func TestConvertOpenAIResponsesRequestDropsPenalties(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
		RelayMode:   relayconstant.RelayModeResponses,
	}

	converted, err := adaptor.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
		Model:            "gpt-5-codex",
		Input:            json.RawMessage(`"hello"`),
		MaxOutputTokens:  lo.ToPtr(uint(128)),
		Temperature:      lo.ToPtr(1.0),
		FrequencyPenalty: json.RawMessage(`1.5`),
		PresencePenalty:  json.RawMessage(`1.5`),
	})
	require.NoError(t, err)

	request, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	assert.Nil(t, request.MaxOutputTokens)
	assert.Nil(t, request.Temperature)
	assert.Nil(t, request.FrequencyPenalty)
	assert.Nil(t, request.PresencePenalty)
}

func TestSetupRequestHeaderAddsCodexTurnIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeCodex,
			ApiKey:            `{"access_token":"codex-token","account_id":"codex-account"}`,
			UpstreamModelName: "gpt-5-codex",
		},
		IsStream: true,
	}
	headers := http.Header{}

	require.NoError(t, (&Adaptor{}).SetupRequestHeader(ctx, &headers, info))
	assert.Equal(t, "Bearer codex-token", headers.Get("Authorization"))
	assert.Equal(t, "codex-account", headers.Get("chatgpt-account-id"))
	assert.Equal(t, "responses=experimental", headers.Get("OpenAI-Beta"))
	assert.Equal(t, "text/event-stream", headers.Get("Accept"))
	assert.Equal(t, "codex_cli_rs", headers.Get("Originator"))
	assert.Equal(t, "codex_cli_rs/0.200.0", headers.Get("User-Agent"))
	assert.Equal(t, "0.200.0", headers.Get("Version"))

	sessionID := headers.Get("Session-Id")
	threadID := headers.Get("Thread-Id")
	turnID := headers.Get("X-Client-Request-Id")
	assert.NoError(t, uuid.Validate(sessionID))
	assert.NoError(t, uuid.Validate(threadID))
	assert.NoError(t, uuid.Validate(turnID))
	assert.Equal(t, sessionID, headers.Get("session_id"))
	assert.Equal(t, sessionID, threadID)
	assert.Equal(t, sessionID+":0", headers.Get("X-Codex-Window-Id"))

	var metadata struct {
		SessionID   string `json:"session_id"`
		ThreadID    string `json:"thread_id"`
		TurnID      string `json:"turn_id"`
		WindowID    string `json:"window_id"`
		RequestKind string `json:"request_kind"`
		Model       string `json:"model"`
	}
	require.NoError(t, common.Unmarshal([]byte(headers.Get("X-Codex-Turn-Metadata")), &metadata))
	assert.Equal(t, sessionID, metadata.SessionID)
	assert.Equal(t, threadID, metadata.ThreadID)
	assert.Equal(t, turnID, metadata.TurnID)
	assert.Equal(t, sessionID+":0", metadata.WindowID)
	assert.Equal(t, "turn", metadata.RequestKind)
	assert.Equal(t, "gpt-5-codex", metadata.Model)
}
