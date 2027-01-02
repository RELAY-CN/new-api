/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package controller

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFingerprintSampleUsesTheChannelAdapterAndModelMapping(t *testing.T) {
	userID := setupChannelCreateTest(t)
	service.InitHttpClient()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		var request dto.GeneralOpenAIRequest
		if !assert.NoError(t, common.DecodeJson(r.Body, &request)) || !assert.Len(t, request.Messages, 1) {
			return
		}
		assert.Equal(t, "mapped-model", request.Model)
		assert.Equal(t, "sample prompt", request.Messages[0].StringContent())
		assert.Greater(t, request.GetMaxTokens(), uint(300))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"1 2 3"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`))
	}))
	defer upstream.Close()
	mapping := `{"gpt-4o-mini":"mapped-model"}`
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), BaseURL: &upstream.URL, Key: t.Name(),
		Models: "gpt-4o-mini", ModelMapping: &mapping, Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, channel.Insert())
	result := testChannelWithPrompt(t.Context(), channel, userID, "", "", false, channelTestPrompt{user: "sample prompt", fingerprint: true})
	require.NoError(t, result.localErr)
	assert.Equal(t, "1 2 3", result.answer)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/?fingerprint=true&endpoint_type=embeddings", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
	c.Set("id", userID)
	TestChannel(c)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
	assert.Equal(t, errFingerprintUnsupported.Error(), response.Message)
}

func TestFingerprintAnswerIgnoresReasoningAndOtherCandidates(t *testing.T) {
	for _, tc := range []struct {
		format types.RelayFormat
		body   string
	}{
		{types.RelayFormatOpenAI, `{"choices":[{"message":{"reasoning_content":"99","content":"1 2"}},{"message":{"content":"3"}}]}`},
		{types.RelayFormatOpenAIResponses, `{"output":[{"type":"reasoning","summary":[{"text":"99"}]},{"type":"message","content":[{"type":"output_text","text":"1 2"}]}]}`},
		{types.RelayFormatClaude, `{"content":[{"type":"thinking","text":"99"},{"type":"text","text":"1 "},{"type":"text","text":"2"}]}`},
		{types.RelayFormatGemini, `{"candidates":[{"content":{"parts":[{"thought":true,"text":"99"},{"text":"1 2"}]}}]}`},
	} {
		answer, err := fingerprintAnswer(tc.format, []byte(tc.body))
		require.NoError(t, err)
		assert.Equal(t, "1 2", answer)
	}
	_, err := fingerprintAnswer(types.RelayFormatOpenAIResponses, []byte(`{"output":[{"type":"reasoning","summary":[{"text":"99"}]}]}`))
	require.Error(t, err)
	_, err = fingerprintAnswer(types.RelayFormatOpenAI, []byte(`{`))
	require.Error(t, err)
}

func TestFingerprintTransportFallbackAndRefusal(t *testing.T) {
	userID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	service.InitHttpClient()
	for _, tc := range []struct {
		name     string
		endpoint constant.EndpointType
		status   int
		message  string
		fallback bool
	}{
		{"stream unavailable", constant.EndpointTypeOpenAI, 400, "Streaming is not supported", true},
		{"no Responses endpoint", constant.EndpointTypeOpenAIResponse, 404, "route unavailable", true},
		{"server returns JSON directly", constant.EndpointTypeOpenAI, 200, "", false},
		{"invalid model", constant.EndpointTypeOpenAI, 404, "model not found", false},
		{"unknown Responses model", constant.EndpointTypeOpenAIResponse, 404, "model not found", false},
		{"non-stream error", constant.EndpointTypeOpenAI, 400, "upstream model not supported", false},
		{"denied", constant.EndpointTypeOpenAI, 403, "not allowed", false},
		{"rate limited", constant.EndpointTypeOpenAI, 429, "try later", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Stream bool `json:"stream"`
				}
				if !assert.NoError(t, common.DecodeJson(r.Body, &req)) {
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) == 1 {
					assert.True(t, req.Stream)
					if tc.status != 200 {
						w.WriteHeader(tc.status)
						_, _ = fmt.Fprintf(w, `{"error":{"message":%q,"type":"invalid_request_error"}}`, tc.message)
						return
					}
				} else {
					assert.False(t, req.Stream)
					assert.Equal(t, "/v1/chat/completions", r.URL.Path)
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"1 2 3"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`))
			}))
			defer server.Close()
			channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), BaseURL: &server.URL, Key: t.Name(), Models: "gpt-4o-mini", Group: "default"}
			require.NoError(t, channel.Insert())
			result := sampleChannelFingerprint(t.Context(), channel, userID, "gpt-4o-mini", string(tc.endpoint), true, channelTestPrompt{user: "sample", fingerprint: true})
			if tc.fallback {
				assert.Equal(t, int32(2), calls.Load())
			} else {
				assert.Equal(t, int32(1), calls.Load())
			}
			if tc.fallback || tc.status == 200 {
				require.NoError(t, result.localErr)
				assert.Equal(t, "1 2 3", result.answer)
				assert.Equal(t, 4, result.promptTokens)
			} else {
				require.Error(t, result.localErr)
			}
		})
	}
}

func TestFingerprintResponsesWebSocketUsesChannelAndReconstructsAnswer(t *testing.T) {
	userID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	service.InitHttpClient()
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/responses", r.URL.Path)
		conn, err := upgrader.Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		_, data, err := conn.ReadMessage()
		if !assert.NoError(t, err) {
			return
		}
		var event map[string]any
		if !assert.NoError(t, common.Unmarshal(data, &event)) {
			return
		}
		assert.Equal(t, "response.create", event["type"])
		assert.Equal(t, "mapped-model", event["model"])
		assert.NotContains(t, event, "stream")
		for _, frame := range []string{`{"type":"response.output_text.delta","delta":"72 75"}`, `{"type":"response.completed","response":{"status":"completed","id":"resp_sample","model":"mapped-model","output":[],"usage":{"input_tokens":8,"output_tokens":3,"total_tokens":11}}}`} {
			assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(frame)))
		}
	}))
	defer server.Close()
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), BaseURL: &server.URL, Key: t.Name(), Models: "gpt-4o-mini", Group: "default", ModelMapping: new(`{"gpt-4o-mini":"mapped-model"}`), Setting: new(`{"responses_websocket_enabled":true}`)}
	require.NoError(t, ch.Insert())
	result := sampleChannelFingerprint(t.Context(), ch, userID, "gpt-4o-mini", "", true, channelTestPrompt{user: "numbers", fingerprint: true, websocket: true})
	require.NoError(t, result.localErr)
	assert.Equal(t, "72 75", result.answer)
	assert.Equal(t, 8, result.promptTokens)
}

func TestFingerprintFallbackAfterUnsupportedWebSocketHandshake(t *testing.T) {
	userID := setupChannelCreateTest(t)
	service.InitHttpClient()
	var handshakes, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			handshakes.Add(1)
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		posts.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"[1,2,3]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`))
	}))
	defer server.Close()
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), BaseURL: &server.URL, Key: t.Name(), Models: "gpt-4o-mini", Group: "default", Setting: new(`{"responses_websocket_enabled":true}`)}
	require.NoError(t, ch.Insert())
	result := sampleChannelFingerprint(t.Context(), ch, userID, "gpt-4o-mini", "", true, channelTestPrompt{user: "numbers", fingerprint: true, websocket: true})
	require.NoError(t, result.localErr)
	assert.Equal(t, "[1,2,3]", result.answer)
	assert.Equal(t, int32(1), handshakes.Load())
	assert.Equal(t, int32(1), posts.Load())
}

func TestFingerprintRejectsInterruptedStreamAndMissingUsage(t *testing.T) {
	userID := setupChannelCreateTest(t)
	service.InitHttpClient()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"[1,2,3]"}}]}`+"\n\n")
	}))
	defer server.Close()
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), BaseURL: &server.URL, Key: t.Name(), Models: "gpt-4o-mini", Group: "default"}
	require.NoError(t, channel.Insert())
	result := sampleChannelFingerprint(t.Context(), channel, userID, "gpt-4o-mini", "", true, channelTestPrompt{user: "numbers", fingerprint: true})
	require.Error(t, result.localErr)
	assert.Empty(t, result.answer)
	_, err := coerceTestUsage((*dto.Usage)(nil), false, 7)
	require.Error(t, err)
	usage, err := coerceTestUsage((*dto.Usage)(nil), true, 7)
	require.NoError(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 7, usage.PromptTokens)
}

func TestFingerprintImageUsesNativeMultimodalInput(t *testing.T) {
	image, err := fingerprintPromptImage("Pick three integers and return a JSON array.")
	require.NoError(t, err)
	data, err := base64.StdEncoding.DecodeString(image)
	require.NoError(t, err)
	_, err = png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	prompt := channelTestPrompt{user: "read image", image: image, fingerprint: true}
	for endpoint, marker := range map[constant.EndpointType]string{
		constant.EndpointTypeOpenAI: `"image_url"`, constant.EndpointTypeOpenAIResponse: `"input_image"`,
		constant.EndpointTypeAnthropic: `"base64"`, constant.EndpointTypeGemini: `"inlineData"`,
	} {
		req := buildTestRequest("model", string(endpoint), nil, true)
		require.NoError(t, prompt.apply(req))
		body, err := common.Marshal(req)
		require.NoError(t, err)
		assert.Contains(t, string(body), marker, endpoint)
		assert.Contains(t, string(body), image, endpoint)
	}
}

func TestFingerprintAnswerCollectsVisibleStreamTextPastLogLimit(t *testing.T) {
	for _, tc := range []struct {
		format types.RelayFormat
		body   string
	}{
		{types.RelayFormatOpenAI, `data: {"choices":[{"index":0,"delta":{"reasoning_content":"99"}}]}
data: {"choices":[{"index":0,"delta":{"content":"1 "}},{"index":1,"delta":{"content":"3"}}]}
data: {"choices":[{"index":0,"delta":{"content":"2"},"finish_reason":"stop"}]}
data: [DONE]`},
		{types.RelayFormatOpenAIResponses, `data: {"type":"response.output_text.delta","delta":"1 "}
data: {"type":"response.output_text.delta","delta":"2"}
data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"1 2"}]}]}}`},
		{types.RelayFormatOpenAIResponses, `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"1 2"}]}]}}`},
		{types.RelayFormatClaude, `data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"99"}}
data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"1 2"}}
data: {"type":"message_stop"}`},
		{types.RelayFormatGemini, `data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"99"},{"text":"1 2"}]},"finishReason":"STOP"}]}`},
	} {
		answer, err := fingerprintAnswer(tc.format, []byte(":"+strings.Repeat(" ", 9000)+"\n"+tc.body))
		require.NoError(t, err)
		assert.Equal(t, "1 2", answer)
	}
	_, err := fingerprintAnswer(types.RelayFormatOpenAIResponses, []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"1\"}\n"+`data: {"type":"response.failed"}`))
	require.Error(t, err)
	for _, terminal := range []string{`data: {"type":"response.incomplete"}`, `data: [DONE]`, `data: {"type":"response.done","response":{"status":"incomplete"}}`} {
		_, err := fingerprintAnswer(types.RelayFormatOpenAIResponses, []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"1\"}\n"+terminal))
		require.Error(t, err)
	}
}

func TestFingerprintScheduleIndependentOfHealthChecks(t *testing.T) {
	setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.SystemTask{}))
	previous := maps.Clone(model.CurrentRequestPolicy().Options)
	oldOptions := common.OptionMap
	common.OptionMap = maps.Clone(previous)
	t.Cleanup(func() {
		require.NoError(t, model.UpdateRequestPolicyOptions(previous))
		common.OptionMap = oldOptions
	})
	t.Setenv("CHANNEL_TEST_FREQUENCY", "")
	t.Setenv("CHANNEL_TEST_ENABLED", "false")
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{
		"monitor_setting.auto_test_fingerprint_enabled": "true",
		"monitor_setting.auto_test_channel_minutes":     "7",
		"monitor_setting.auto_test_fingerprint_minutes": "13",
		"monitor_setting.fingerprint_test_targets":      `[]`,
	}))
	assert.False(t, fingerprintTestHandler{}.Enabled(), "an old switch without selected channels must not start a scan")
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{"monitor_setting.fingerprint_test_targets": `[{"channel_id":7,"models":["a"]}]`}))
	assert.True(t, fingerprintTestHandler{}.Enabled())
	assert.False(t, channelTestHandler{}.Enabled())
	assert.Equal(t, 7*time.Minute, channelTestHandler{}.Interval())
	assert.Equal(t, 13*time.Minute, fingerprintTestHandler{}.Interval())
}

func TestScheduledTestChannelsKeepExplicitModelsAndSkipRemovedTargets(t *testing.T) {
	setupChannelCreateTest(t)
	preferred := "b"
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled, Models: "a, b, c"},
		{Id: 2, Status: common.ChannelStatusAutoDisabled, Models: "a,b", TestModel: &preferred},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled, Models: "a"},
		{Id: 4, Status: common.ChannelStatusEnabled, Models: "a"},
		{Id: 5, Status: common.ChannelStatusEnabled, Models: "a"},
	}
	require.NoError(t, model.DB.Create(&channels).Error)
	selected, _, err := scheduledTestChannels(nil)
	require.NoError(t, err)
	assert.Empty(t, selected)
	selected, names, err := scheduledTestChannels([]operation_setting.ChannelTestTarget{
		{ChannelID: 1, Models: []string{"b", "c", "gone"}}, {ChannelID: 2}, {ChannelID: 3},
		{ChannelID: 4, Models: []string{"gone"}}, {ChannelID: 99},
	})
	require.NoError(t, err)
	require.Len(t, selected, 2)
	assert.ElementsMatch(t, []int{1, 2}, []int{selected[0].Id, selected[1].Id})
	assert.Equal(t, []string{"b", "c"}, names[1])
	assert.Equal(t, []string{"b"}, names[2])
}

func TestFingerprintEntriesPreferExactGroupAndHigherPriorityAmongSuccessfulChecks(t *testing.T) {
	original := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(original)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"internal":2}`))
	high := int64(10)
	entries := fingerprintEntries([]fingerprintDetection{
		{&model.Channel{Id: 1, Group: "all", Priority: &high}, "a", service.FingerprintResult{Candidate: "wildcard"}},
		{&model.Channel{Id: 2, Group: "default"}, "a", service.FingerprintResult{Candidate: "exact"}},
		{&model.Channel{Id: 3, Group: "internal", Priority: &high}, "a", service.FingerprintResult{Candidate: "priority"}},
		{&model.Channel{Id: 4, Group: "internal"}, "a", service.FingerprintResult{Candidate: "other"}},
	})
	require.Len(t, entries, 3)
	assert.Equal(t, "wildcard", entries[0].Candidate)
	assert.Equal(t, "exact", entries[1].Candidate)
	assert.Equal(t, "priority", entries[2].Candidate)
}

func TestFingerprintTaskResultRejectsOversizedStoredResult(t *testing.T) {
	result := fingerprintTaskResult{Entries: []fingerprintTaskEntry{{Model: strings.Repeat("m", maxFingerprintTaskResultBytes)}}}
	_, err := encodeFingerprintTaskResult(result)
	require.ErrorContains(t, err, "storage limit")
}
