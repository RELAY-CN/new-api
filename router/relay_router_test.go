package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAICompatibilityAliases(t *testing.T) {
	h := newRelayHarness(t)
	settings := model_setting.GetGlobalSettings()
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	const claude = `{"model":"` + relayTestModel + `-cc","max_tokens":32,"system":"x-anthropic-billing-header: cch=123;\nkeep","messages":[{"role":"user","content":"hello"}]}`
	const gemini = `{"systemInstruction":{"parts":[{"text":"keep"}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
	const geminiPath = "/v1beta/models/" + relayTestModel + "-gg:generateContent"
	ch := h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "test"))
	assert.GreaterOrEqual(t, h.post(t, "/v1/messages", claude).status, 400)
	assert.Empty(t, h.upstream.captured())
	settings.AnthropicToOpenAIEnabled, settings.GeminiToOpenAIEnabled = true, true
	for _, tc := range []struct {
		name, path, body, want string
		kind                   int
	}{
		{"anthropic", "/v1/messages", claude, `"type":"message"`, constant.ChannelTypeNewAPI},
		{"gemini", geminiPath, gemini, `"candidates"`, constant.ChannelTypeSub2API},
		{"anthropic stream", "/v1/messages", strings.Replace(claude, `"max_tokens"`, `"stream":true,"max_tokens"`, 1), "message_stop", constant.ChannelTypeOpenAI},
		{"gemini stream", "/v1/models/" + relayTestModel + "-gg:streamGenerateContent?alt=sse", gemini, "data: ", constant.ChannelTypeOpenAI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.upstream.reset()
			ch.Type = tc.kind
			ch.ModelMapping = common.GetPointer(`{"` + relayTestModel + `":"gpt-5.5"}`)
			h.install(t, ch)
			native := h.newChannel(constant.ChannelTypeAnthropic, "native")
			native.Priority = common.GetPointer(int64(100))
			require.NoError(t, native.Insert())
			model.InitChannelCache()
			result := h.post(t, tc.path, tc.body)
			require.Equal(t, http.StatusOK, result.status, result.body)
			assert.Contains(t, result.body, tc.want)
			assert.Contains(t, result.body, "hi")
			assert.Equal(t, relayTestModel, result.log.ModelName)
			assert.Positive(t, result.quota)
			requests := h.upstream.captured()
			require.Len(t, requests, 1)
			assert.Equal(t, "/v1/chat/completions", requests[0].URL)
			assert.Equal(t, "gpt-5.5", ojson.Get(requests[0].Body, "model").String())
			assert.Equal(t, "keep", ojson.Get(requests[0].Body, "messages.0.content").String())
			assert.Equal(t, "hello", ojson.Get(requests[0].Body, "messages.1.content").String())
		})
	}
	h.upstream.reset()
	assert.GreaterOrEqual(t, h.post(t, "/v1/chat/completions", strings.Replace(relayTestBody, relayTestModel, relayTestModel+"-cc", 1)).status, 400)
	assert.GreaterOrEqual(t, h.post(t, strings.Replace(geminiPath, "-gg", "-cc", 1), gemini).status, 400)
	h.install(t, h.newChannel(constant.ChannelTypeGemini, "native"))
	assert.GreaterOrEqual(t, h.post(t, geminiPath, gemini).status, 400)
	assert.Empty(t, h.upstream.captured())
}

func TestOpenAICompatibilityToolNumbers(t *testing.T) {
	h := newRelayHarness(t)
	settings := model_setting.GetGlobalSettings()
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	settings.AnthropicToOpenAIEnabled, settings.GeminiToOpenAIEnabled = true, true
	settings.ChatCompletionsToResponsesPolicy.Enabled = false
	const args = `{"values":[9007199254740993,-9007199254740993,0.1234567890123456789]}`
	const claudeCall = `{"type":"tool_use","id":"call_1","name":"lookup","input":` + args + `}`
	const geminiCall = `{"functionCall":{"id":"call_1","name":"lookup","args":` + args + `}}`
	for _, tc := range []struct {
		name, path, history, reply string
		channel                    int
	}{
		{
			name: "Claude", path: "/v1/messages", channel: constant.ChannelTypeAnthropic,
			history: `{"model":"` + relayTestModel + `-cc","max_tokens":32,"messages":[
				{"role":"user","content":"lookup"},{"role":"assistant","content":[` + claudeCall + `]},
				{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"{\"score\":0.1234567890123456789}"}]}]}`,
			reply: `{"type":"message","role":"assistant","content":[` + claudeCall + `],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":20}}`,
		},
		{
			name: "Gemini", path: "/v1beta/models/" + relayTestModel + "-gg:generateContent", channel: constant.ChannelTypeGemini,
			history: `{"contents":[{"role":"user","parts":[{"text":"lookup"}]},{"role":"model","parts":[` + geminiCall + `]},
				{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"lookup","response":{"score":0.1234567890123456789}}}]}]}`,
			reply: `{"candidates":[{"content":{"role":"model","parts":[` + geminiCall + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "test"))
			h.upstream.reset()
			h.upstream.respond = respondWith(http.StatusOK, "application/json", chatReply)
			result := h.post(t, tc.path, tc.history)
			require.Equal(t, http.StatusOK, result.status, result.body)
			requests := h.upstream.captured()
			require.Len(t, requests, 1)
			assert.Equal(t, args, ojson.Get(requests[0].Body, "messages.1.tool_calls.0.function.arguments").String())
			assert.Equal(t, `{"score":0.1234567890123456789}`, ojson.Get(requests[0].Body, "messages.2.content").String())

			h.install(t, h.newChannel(tc.channel, "test"))
			h.upstream.respond = respondWith(http.StatusOK, "application/json", tc.reply)
			result = h.post(t, "/v1/chat/completions", relayTestBody)
			require.Equal(t, http.StatusOK, result.status, result.body)
			assert.Equal(t, args, ojson.Get(result.body, "choices.0.message.tool_calls.0.function.arguments").String())
		})
	}
}

func TestOpenAICompatibilityCacheAndResponses(t *testing.T) {
	h := newRelayHarness(t)
	settings := model_setting.GetGlobalSettings()
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	settings.AnthropicToOpenAIEnabled, settings.GeminiToOpenAIEnabled = true, true
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{
		Enabled: true, AllChannels: true, ModelPatterns: []string{"^" + relayTestModel + "$"},
	}
	const claude = `{"model":"` + relayTestModel + `-cc","max_tokens":32,"system":"x-anthropic-billing-header: cch=123;\nkeep","messages":[{"role":"user","content":"hello"}]}`
	const gemini = `{"systemInstruction":{"parts":[{"text":"keep"}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
	const geminiPath = "/v1beta/models/" + relayTestModel + "-gg:generateContent"
	const reply = `{"id":"resp_1","object":"response","status":"completed","model":"` + relayTestModel + `","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":1000,"output_tokens":500,"total_tokens":1500}}`
	h.upstream.respond = respondWith(http.StatusOK, "application/json", reply)
	for _, tc := range []struct{ path, body, field, headers string }{
		{"/v1/messages", claude, "content.0.text", `{"*":"","x-goog-explicit":"fixed"}`},
		{geminiPath, gemini, "candidates.0.content.parts.0.text", `{"re:.*":"","x-goog-explicit":"fixed"}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			ch := h.newChannel(constant.ChannelTypeOpenAI, "test")
			ch.HeaderOverride = &tc.headers
			h.install(t, ch)
			h.upstream.reset()
			dynamic := []string{"Anthropic-Beta", "X-Anthropic-Billing-Header", "X-Stainless-Retry-Count", "X-Goog-Api-Client", "X-Gemini-Session"}
			for _, id := range []string{"123", "456"} {
				req, err := http.NewRequest(http.MethodPost, h.gateway.URL+tc.path, strings.NewReader(strings.Replace(tc.body, "cch=123", "cch="+id, 1)))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+relayTestToken)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Client-Trace", id)
				for _, header := range dynamic {
					req.Header.Set(header, id)
				}
				resp, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				body, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				require.NoError(t, err)
				h.waitIdle(t)
				require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
				assert.Equal(t, "hi", ojson.Get(string(body), tc.field).String(), string(body))
			}
			requests := h.upstream.captured()
			require.Len(t, requests, 2)
			assert.Equal(t, "/v1/responses", requests[0].URL)
			assert.Equal(t, relayTestModel, ojson.Get(requests[0].Body, "model").String())
			assert.Contains(t, requests[0].Body, "keep")
			assert.NotContains(t, requests[0].Body, "cch=")
			assert.Equal(t, requests[0].Body, requests[1].Body)
			for _, header := range dynamic {
				assert.Empty(t, requests[0].Header.Get(header), header)
			}
			assert.Equal(t, "fixed", requests[0].Header.Get("X-Goog-Explicit"))
			assert.Equal(t, "456", requests[1].Header.Get("X-Client-Trace"))
		})
	}
	t.Run("Gemini tool media via Responses", func(t *testing.T) {
		h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "test"))
		h.upstream.reset()
		const body = `{"tools":[{"functionDeclarations":[{"name":"read","parametersJsonSchema":{"type":"object"}}]}],
			"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["read"]}},"contents":[
			{"role":"user","parts":[{"text":"read"}]},
			{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"read"}}]},
			{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"read","response":{"ok":true},"parts":[
				{"inlineData":{"mimeType":"application/pdf","data":"data:application/pdf;base64,JVBERi0xLjc"}}
			]}}]}
		]}`
		result := h.post(t, geminiPath, body)
		require.Equal(t, http.StatusOK, result.status, result.body)
		requests := h.upstream.captured()
		require.Len(t, requests, 1)
		assert.Equal(t, "/v1/responses", requests[0].URL)
		input := ojson.Get(requests[0].Body, "input").Array()
		require.NotEmpty(t, input)
		assert.JSONEq(t, `[{"type":"input_file","filename":"document.pdf","file_data":"data:application/pdf;base64,JVBERi0xLjc="}]`, input[len(input)-1].Get("content").Raw)

		h.upstream.reset()
		protoBody := strings.NewReplacer(
			`"functionCall"`, `"function_call"`, `"functionResponse"`, `"function_response"`,
			`"functionDeclarations"`, `"function_declarations"`, `"parametersJsonSchema"`, `"parameters_json_schema"`,
			`"toolConfig"`, `"tool_config"`, `"functionCallingConfig"`, `"function_calling_config"`,
			`"allowedFunctionNames"`, `"allowed_function_names"`,
		).Replace(body)
		result = h.post(t, geminiPath, protoBody)
		require.Equal(t, http.StatusOK, result.status, result.body)
		protoRequests := h.upstream.captured()
		require.Len(t, protoRequests, 1)
		assert.JSONEq(t, ojson.Get(requests[0].Body, "input").Raw, ojson.Get(protoRequests[0].Body, "input").Raw)
		assert.JSONEq(t, `[{"type":"function","name":"read","parameters":{"type":"object"}}]`, ojson.Get(protoRequests[0].Body, "tools").Raw)
		assert.JSONEq(t, `{"type":"function","name":"read"}`, ojson.Get(protoRequests[0].Body, "tool_choice").Raw)

		h.upstream.reset()
		result = h.post(t, geminiPath, strings.Replace(body, "JVBERi0xLjc", "a!b=", 1))
		assert.Equal(t, http.StatusBadRequest, result.status, result.body)
		assert.Zero(t, result.quota)
		assert.Empty(t, h.upstream.captured())
	})
	for _, field := range []string{"cachedContent", "cached_content"} {
		h.upstream.reset()
		result := h.post(t, geminiPath, `{"`+field+`":"cachedContents/1",`+gemini[1:])
		assert.Equal(t, http.StatusBadRequest, result.status, result.body)
		assert.Zero(t, result.quota)
		assert.Empty(t, h.upstream.captured())
	}

	settings.ChatCompletionsToResponsesPolicy.Enabled = false
	ch := h.newChannel(constant.ChannelTypeCodex, `{"access_token":"test","account_id":"test"}`)
	ch.SetSetting(dto.ChannelSettings{SystemPrompt: "channel", SystemPromptOverride: true})
	h.install(t, ch)
	h.upstream.respond = respondWith(http.StatusOK, "text/event-stream",
		`data: {"type":"response.output_text.delta","delta":"hi"}`+"\n\n"+
			`data: {"type":"response.completed","response":`+reply+`}`+"\n\n")
	result := h.post(t, "/v1/messages", claude)
	require.Equal(t, http.StatusOK, result.status, result.body)
	assert.Equal(t, "hi", ojson.Get(result.body, "content.0.text").String(), result.body)
	assert.Positive(t, result.quota)
	requests := h.upstream.captured()
	require.Len(t, requests, 1)
	assert.Equal(t, "/backend-api/codex/responses", requests[0].URL)
	assert.Equal(t, "text/event-stream", requests[0].Header.Get("Accept"))
	assert.True(t, ojson.Get(requests[0].Body, "stream").Bool())
	assert.Equal(t, "channel\nkeep", ojson.Get(requests[0].Body, "instructions").String())
}

func TestOpenAICompatibilityDiscovery(t *testing.T) {
	h := newRelayHarness(t)
	settings := model_setting.GetGlobalSettings()
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	settings.AnthropicToOpenAIEnabled = true
	settings.GeminiToOpenAIEnabled = true
	ch := h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "test"))
	get := func(path string, protocol constant.EndpointType) string {
		t.Helper()
		require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", h.tokenID).Update("client_protocol", protocol).Error)
		req, err := http.NewRequest(http.MethodGet, h.gateway.URL+path, nil)
		require.NoError(t, err)
		if protocol == constant.EndpointTypeAnthropic {
			req.Header.Set("x-api-key", relayTestToken)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			req.Header.Set("Authorization", "Bearer "+relayTestToken)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		return string(body)
	}
	const cc = relayTestModel + "-cc"
	const gg = relayTestModel + "-gg"
	claude := get("/v1/models", constant.EndpointTypeAnthropic)
	assert.Equal(t, cc, ojson.Get(claude, "last_id").String(), claude)
	assert.Equal(t, cc, ojson.Get(get("/v1/models/"+cc, constant.EndpointTypeAnthropic), "id").String())
	assert.NotContains(t, claude, gg)
	gemini := get("/v1beta/models", constant.EndpointTypeGemini)
	assert.Contains(t, gemini, gg)
	assert.NotContains(t, gemini, cc)
	assert.Equal(t, gg, ojson.Get(get("/v1beta/models/"+gg, constant.EndpointTypeGemini), "name").String())
	openai := get("/v1/models", constant.EndpointTypeOpenAI)
	assert.NotContains(t, openai, cc)
	assert.NotContains(t, openai, gg)
	settings.PassThroughRequestEnabled = true
	assert.NotContains(t, get("/v1/models", constant.EndpointTypeAnthropic), cc)
	settings.PassThroughRequestEnabled = false
	ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: true})
	h.install(t, ch)
	assert.NotContains(t, get("/v1beta/models", constant.EndpointTypeGemini), gg)
	const path = "/v1beta/models/" + gg + ":generateContent"
	const body = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	assert.GreaterOrEqual(t, h.post(t, path, body).status, 400)
	ch.SetSetting(dto.ChannelSettings{})
	h.install(t, ch)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", h.tokenID).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "other"}).Error)
	assert.NotContains(t, get("/v1beta/models", constant.EndpointTypeGemini), gg)
	assert.Equal(t, http.StatusForbidden, h.post(t, path, body).status)
	assert.Empty(t, h.upstream.captured())
}

func TestDownstreamClientRelayPolicy(t *testing.T) {
	h := newRelayHarness(t)
	settings := model_setting.GetGlobalSettings()
	saved := settings.DownstreamClientPolicy
	t.Cleanup(func() { settings.DownstreamClientPolicy = saved })
	require.NoError(t, common.UnmarshalJsonStr(`{"enabled":true,"allow":[{"originator":"cli","ua_contains":["example"]}],"deny":[{"ua_contains":["old"]}]}`, &settings.DownstreamClientPolicy))
	for _, path := range []string{
		"/v1/models",
		"/v1beta/models",
		"/v1/responses",
		"/mj/image/not-found",
		"/fast/mj/image/not-found",
		"/v1/tasks/not-found/artifacts/test/content",
	} {
		req, err := http.NewRequest(http.MethodGet, h.gateway.URL+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+relayTestToken)
		req.Header.Set("Originator", "CLI")
		req.Header.Set("User-Agent", "Example old")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, path)
	}
	result := h.post(t, "/v1/chat/completions", relayTestBody)
	assert.Equal(t, http.StatusForbidden, result.status)
	assert.Zero(t, result.quota)
	assert.Empty(t, h.upstream.captured())
}

func TestRelayClientCancellationDoesNotBlameChannel(t *testing.T) {
	h := newRelayHarness(t)
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
	retries := common.RetryTimes
	common.RetryTimes = 1
	t.Cleanup(func() { common.RetryTimes = retries })

	started, stopped := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(upstream.Close)
	channel := h.newChannel(constant.ChannelTypeOpenAI, "test")
	channel.BaseURL = &upstream.URL
	h.install(t, channel)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+"/v1/chat/completions", strings.NewReader(relayTestBody))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+relayTestToken)
	request.Header.Set("Content-Type", "application/json")
	finished := make(chan error, 1)
	go func() {
		response, err := http.DefaultClient.Do(request)
		if response != nil {
			response.Body.Close()
		}
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not receive request")
	}
	cancel()
	require.ErrorIs(t, <-finished, context.Canceled)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not stop after client cancellation")
	}
	h.waitIdle(t)
	assert.EqualValues(t, 1, calls.Load())
	var failures int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ? AND type = ?", channel.Id, model.LogTypeError).Count(&failures).Error)
	assert.Zero(t, failures, "client cancellation must not be recorded as a channel failure")

	// 活跃客户端的真实上游故障仍应重试。
	channel.BaseURL = &h.upstream.URL
	h.install(t, channel)
	require.NoError(t, h.newChannel(channel.Type, "alternate").Insert())
	model.InitChannelCache()
	h.upstream.respond = func(w http.ResponseWriter, attempt int, request capturedRequest) {
		if attempt == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"message":"temporary failure","type":"server_error"}}`)
			return
		}
		writeChat(w, request)
	}
	result := h.post(t, "/v1/chat/completions", relayTestBody)
	assert.Equal(t, http.StatusOK, result.status, result.body)
	assert.Len(t, h.upstream.captured(), 2)
}

func TestImageSVGAuthorBilling(t *testing.T) {
	h := newRelayHarness(t)
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error { saved[key] = value; return nil }))
	prices := ratio_setting.ModelPrice2JSONString()
	selfUse := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = selfUse
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"svg-image":"tiered_expr","svg-author":"tiered_expr","fixed-author":"tiered_expr","mixed-author":"tiered_expr","expensive-author":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"svg-image":"tier(\"image\",p*5+c*30)","svg-author":"tier(\"author\",p*0.75+c*4.5)","fixed-author":"param(\"output_format\") == \"svg\" ? tier(\"fixed\",fixed(0.01)) : tier(\"token\",p)","mixed-author":"len == 0 ? tier(\"fixed\",fixed(0.01)) : tier(\"token\",p)","expensive-author":"tier(\"author\",fixed(201))"}`,
	}))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"legacy-author":0.01,"free-image":0}`))
	channel := h.newChannel(constant.ChannelTypeOpenAI, "test")
	channel.Models = "svg-image"
	h.install(t, channel)
	const path = "/v1/images/generations"
	const prefix = `{"model":"svg-image","prompt":"circle","output_format":"svg"`
	for _, tc := range []struct {
		name, suffix string
		status       int
	}{
		{"missing author", `}`, http.StatusBadRequest},
		{"unpriced in self-use", `,"svg":{"model":"unpriced-author"}}`, http.StatusBadRequest},
		{"multiple images", `,"n":2,"svg":{"model":"svg-author"}}`, http.StatusBadRequest},
		{"client stream", `,"stream":true,"svg":{"model":"svg-author"}}`, http.StatusBadRequest},
		{"insufficient balance", `,"svg":{"model":"expensive-author"}}`, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := h.post(t, path, prefix+tc.suffix)
			assert.Equal(t, tc.status, result.status, result.body)
			assert.Zero(t, result.quota)
			assert.Empty(t, h.upstream.captured())
		})
	}
	const response = `{"data":[{"b64_json":"PHN2Zy8+"}],"usage":{"input_tokens":89,"output_tokens":824},"svg_usage":{"model":"response-model-must-not-reprice","input_tokens":1599,"output_tokens":155,"reasoning_tokens":80,"total_tokens":99999}}`
	h.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, response)
	}
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeNewAPI, constant.ChannelTypeAdvancedCustom} {
		t.Run(fmt.Sprint(channelType), func(t *testing.T) {
			channel.Type = channelType
			channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: path, UpstreamPath: path}}}})
			h.install(t, channel)
			before, err := model.GetUserQuota(h.userID, true)
			require.NoError(t, err)
			result := h.post(t, path, prefix+`,"svg":{"model":"svg-author"}}`)
			require.Equal(t, http.StatusOK, result.status, result.body)
			assert.JSONEq(t, response, result.body)
			assert.Equal(t, 13531, result.quota)
			assert.Equal(t, result.quota, result.log.Quota)
			after, err := model.GetUserQuota(h.userID, true)
			require.NoError(t, err)
			assert.Equal(t, 13531, before-after)
			assert.Equal(t, "svg-author", ojson.Get(result.log.Other, "svg_author.billing_model").String())
			assert.EqualValues(t, 1754, ojson.Get(result.log.Other, "svg_author.usage.total_tokens").Int())
			assert.EqualValues(t, 948, ojson.Get(result.log.Other, "svg_author.quota").Int())
		})
	}
	plain := h.post(t, path, `{"model":"svg-image","prompt":"circle","output_format":"png"}`)
	assert.Equal(t, 12583, plain.quota)
	assert.False(t, ojson.Get(plain.log.Other, "svg_author").Exists())
	for _, override := range []string{`{"svg":{"model":"another-author"}}`, `{"stream":true}`, `{"output_format":"png"}`} {
		channel.ParamOverride = &override
		h.install(t, channel)
		h.upstream.reset()
		result := h.post(t, path, prefix+`,"svg":{"model":"svg-author"}}`)
		assert.Equal(t, http.StatusBadRequest, result.status, result.body)
		assert.Zero(t, result.quota)
		assert.Empty(t, h.upstream.captured())
	}
	channel.ParamOverride = nil
	h.install(t, channel)
	for _, passthrough := range []bool{false, true} {
		channel.Type = constant.ChannelTypeOpenAI
		channel.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: passthrough})
		h.install(t, channel)
		h.upstream.reset()
		contentType, body := multipartRequest(t, map[string]string{"model": "svg-image", "prompt": "circle", "output_format": "svg", "svg": `{"model":"svg-author"}`}, formFile{field: "image", filename: "input.png", contentType: "image/png", content: []byte("image")})
		result := h.send(t, "/v1/images/edits", contentType, body)
		assert.Equal(t, http.StatusBadRequest, result.status, result.body)
		assert.Zero(t, result.quota)
		assert.Empty(t, h.upstream.captured())
	}
	channel.SetSetting(dto.ChannelSettings{})
	h.install(t, channel)
	for _, tc := range []struct {
		author, usage string
		extra         int
	}{
		{"fixed-author", "", 5000}, {"legacy-author", "", 5000}, {"mixed-author", "", 0},
		{"svg-author", `,"svg_usage":{"input_tokens":-1,"output_tokens":4}`, 0},
		{"svg-author", `,"svg_usage":{"input_tokens":1,"output_tokens":4,"reasoning_tokens":5}`, 0},
		{"svg-author", `,"svg_usage":{"input_tokens":2147483648,"output_tokens":4}`, 0},
		{"svg-author", `,"svg_usage":{"input_tokens":1}`, 0},
		{"mixed-author", `,"svg_usage":{"input_tokens":0,"output_tokens":0}`, 5000},
	} {
		h.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"b64_json":"ok"}],"usage":{"input_tokens":89,"output_tokens":824}`+tc.usage+`}`)
		}
		result := h.post(t, path, prefix+`,"svg":{"model":"`+tc.author+`"}}`)
		require.Equal(t, http.StatusOK, result.status, result.body)
		assert.Equal(t, 12583+tc.extra, result.quota, tc.author+tc.usage)
		assert.EqualValues(t, tc.extra, ojson.Get(result.log.Other, "svg_author.quota").Int())
	}
	h.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: unexpected SVG stream\n\n")
	}
	stream := h.post(t, path, prefix+`,"svg":{"model":"fixed-author"}}`)
	assert.Equal(t, http.StatusBadGateway, stream.status, stream.body)
	assert.NotContains(t, stream.body, "unexpected SVG stream")
	assert.Zero(t, stream.quota, "both reservations must be refunded")
	channel.Models = "free-image"
	h.install(t, channel)
	h.upstream.reset()
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", h.tokenID).Update("remain_quota", 10_000_000).Error)
	limited := h.post(t, path, `{"model":"free-image","prompt":"circle","output_format":"svg","svg":{"model":"expensive-author"}}`)
	assert.Equal(t, http.StatusForbidden, limited.status, limited.body)
	assert.Zero(t, limited.quota)
	assert.Empty(t, h.upstream.captured())
}

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}, &model.Option{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	})
}
