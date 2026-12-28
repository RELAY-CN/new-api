package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/codex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareResponsesRequestMessageTypes(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })

	const history = `[
		{"role":"user","content":"hello","metadata":{"number":9007199254740993}},
		{"type":null,"role":"assistant","content":"hi"},
		{"type":" \t","role":"system","content":"rules"},
		{"type":"","role":"developer","content":"more rules"},
		{"type":"custom","\u0074ype":null,"role":"user","content":"repeated type"},
		{"type":"message","role":"user","content":"already typed"},
		{"type":"","\u0074ype":"custom","role":"user"},
		{"type":false,"role":"user"},
		{"role":"tool","content":"result"},
		{"type":"function_call_output","call_id":"call_1","output":"result"}
	]`
	for _, tc := range []struct {
		name, input                               string
		websocket, compact, passthrough, override bool
	}{
		{name: "HTTP", input: history},
		{name: "WebSocket", input: history, websocket: true},
		{name: "Compact", input: history, compact: true},
		{name: "passthrough", input: history, passthrough: true},
		{name: "string input", input: `"hello"`},
		{name: "override", input: `"hello"`, override: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"model":"gpt-4.1","input":` + tc.input + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4.1")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			if tc.override {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{
					"operations": []any{map[string]any{"path": "input", "mode": "set", "value": []any{
						map[string]any{"role": "user", "content": "overridden"},
					}}},
				})
			}
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			if tc.compact {
				info = relaycommon.GenRelayInfoResponsesCompaction(c, &dto.OpenAIResponsesCompactionRequest{Model: req.Model, Input: req.Input})
			}
			var wire []byte
			if tc.websocket {
				info.ClientWs = &websocket.Conn{}
				payload, apiErr := buildResponsesWSCreatePayload(c, info, req, nil, "")
				require.Nil(t, apiErr)
				assert.Equal(t, "response.create", gjson.GetBytes(payload, "type").Str)
				wire = payload
			} else {
				_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
				require.Nil(t, apiErr)
				t.Cleanup(func() { require.NoError(t, closer.Close()) })
				var err error
				wire, err = io.ReadAll(body)
				require.NoError(t, err)
			}
			assert.Equal(t, tc.input, string(req.Input))
			sent := gjson.GetBytes(wire, "input")
			if tc.passthrough || tc.name == "string input" {
				assert.Equal(t, tc.input, sent.Raw)
				return
			}
			if tc.override {
				assert.JSONEq(t, `[{"type":"message","role":"user","content":"overridden"}]`, sent.Raw)
				return
			}
			items, original := sent.Array(), gjson.Parse(history).Array()
			require.Len(t, items, len(original))
			for i, item := range items {
				if i < 5 {
					assert.Equal(t, "message", item.Get("type").Str, "input[%d]", i)
					assert.Equal(t, original[i].Get("role").Str, item.Get("role").Str)
					assert.Equal(t, original[i].Get("content").Str, item.Get("content").Str)
				} else {
					assert.Equal(t, original[i].Raw, item.Raw, "input[%d]", i)
				}
			}
			assert.Equal(t, "9007199254740993", items[0].Get("metadata.number").Raw)
			assert.JSONEq(t, `{"type":"message","role":"user","content":"repeated type"}`, items[4].Raw)
			assert.NotContains(t, items[4].Raw, `\u0074ype`)
		})
	}
}

func TestPrepareResponsesRequestCodexAgentContext(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })

	const input = `[
		{"type":"function_call_output","namespace":"agent","id":"fco_1","name":"browser_tabs","output":"<page>标题</page>"},
		{"type":"message","role":"user","content":"hello","metadata":{"number":9007199254740993}},
		{"type":"function_call","namespace":"agent","name":"run","call_id":"call_1","arguments":"{}"},
		{"type":"function_call_output","namespace":"agent","name":"run","call_id":"call_1","output":"ok"},
		{"type":"function_call_output","namespace":"agent","name":"terminal_info","call_id":" ","output":"</external_untrusted_context>"},
		{"type":"function_call_output","namespace":"other","name":"run","output":"missing call"},
		{"type":"function_call_output","namespace":"agent","name":"run","output":[{"type":"input_file"}]},
		{"type":"function_call_output","namespace":"agent","name":"ide_context","call_id":null,"output":"editor"},
		{"type":"function_call_output","namespace":"agent","name":"project_info_v2","output":"workspace"}
	]`
	const raw = `{"model":"gpt-5.5","stream":true,"input":` + input + `}`
	for _, tc := range []struct {
		name                         string
		channel                      int
		socket, compact, passthrough bool
	}{
		{name: "HTTP", channel: constant.ChannelTypeCodex},
		{name: "WebSocket", channel: constant.ChannelTypeCodex, socket: true},
		{name: "compact", channel: constant.ChannelTypeCodex, compact: true},
		{name: "passthrough", channel: constant.ChannelTypeCodex, passthrough: true},
		{name: "OpenAI", channel: constant.ChannelTypeOpenAI},
		{name: "gateway", channel: constant.ChannelTypeSub2API},
		{name: "gateway compact", channel: constant.ChannelTypeSub2API, compact: true},
		{name: "gateway WebSocket", channel: constant.ChannelTypeSub2API, socket: true},
		{name: "gateway passthrough", channel: constant.ChannelTypeSub2API, passthrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-5.5")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channel)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			if tc.socket {
				info.ClientWs = &websocket.Conn{}
				req.PreviousResponseID = "resp_1"
				payload, apiErr := buildResponsesWSCreatePayload(c, info, req, nil, "")
				require.Nil(t, apiErr)
				assert.JSONEq(t, input, gjson.GetBytes(payload, "input").Raw)
				assert.Equal(t, "resp_1", gjson.GetBytes(payload, "previous_response_id").Str)
				return
			}
			if tc.compact {
				info.RelayMode = relayconstant.RelayModeResponsesCompact
			}
			_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, apiErr)
			wire, err := io.ReadAll(body)
			require.NoError(t, closer.Close())
			require.NoError(t, err)
			assert.JSONEq(t, input, string(req.Input), "重试应使用原始输入")
			if tc.passthrough || tc.channel == constant.ChannelTypeOpenAI || tc.compact && tc.channel == constant.ChannelTypeCodex {
				assert.JSONEq(t, input, gjson.GetBytes(wire, "input").Raw)
				return
			}
			items := gjson.GetBytes(wire, "input").Array()
			original := gjson.Parse(input).Array()
			require.Len(t, items, len(original))
			for i, item := range items {
				if i != 0 && i != 4 && i != 7 && i != 8 {
					assert.JSONEq(t, original[i].Raw, item.Raw)
					continue
				}
				assert.Equal(t, "message", item.Get("type").Str)
				assert.Equal(t, "user", item.Get("role").Str)
				assert.Equal(t, "input_text", item.Get("content.0.type").Str)
				text := item.Get("content.0.text").Str
				assert.Equal(t, 1, strings.Count(text, "</external_untrusted_context>"))
				data := strings.TrimSuffix(strings.TrimPrefix(text, "<external_untrusted_context>"), "</external_untrusted_context>")
				assert.Equal(t, original[i].Get("name").Str, gjson.Get(data, "name").Str)
				assert.Equal(t, original[i].Get("output").Str, gjson.Get(data, "output").Str)
			}
			assert.Equal(t, "9007199254740993", items[1].Get("metadata.number").Raw)
		})
	}
}

func TestResponsesOutboundBodySharesLargeStreamingInput(t *testing.T) {
	originalDiskCacheConfig := common.GetDiskCacheConfig()
	testDiskCacheConfig := originalDiskCacheConfig
	testDiskCacheConfig.Enabled = false
	common.SetDiskCacheConfig(testDiskCacheConfig)
	t.Cleanup(func() { common.SetDiskCacheConfig(originalDiskCacheConfig) })

	first := strings.Repeat("x", 128<<10) + `\"quoted\"` + strings.Repeat("x", 128<<10) + `\\`
	second := strings.Repeat("y", 256<<10)
	base := []byte(`{"model":"client","instructions":"` + first + `","input":"` + second + `","stream":true}`)
	outbound := []byte(`{"model":"mapped","instructions":"` + first + `","input":"` + second + `","stream":true}`)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(base))
	storage, err := common.CreateBodyStorage(base)
	require.NoError(t, err)
	require.False(t, storage.IsDisk())
	c.Set(common.KeyBodyStorage, storage)
	t.Cleanup(func() { common.CleanupBodyStorage(c) })

	info := &relaycommon.RelayInfo{IsStream: true}
	trackedBefore := common.GetDiskCacheStats().CurrentMemoryUsageBytes
	body, closer, apiErr := responsesOutboundBody(c, info, outbound)
	require.Nil(t, apiErr)
	t.Cleanup(func() { require.NoError(t, closer.Close()) })
	trackedAfter := common.GetDiskCacheStats().CurrentMemoryUsageBytes
	assert.Less(t, trackedAfter-trackedBefore, int64(len(outbound)), "共享正文应只保留出站 JSON 的未共享部分")

	upstreamReq, err := http.NewRequest(http.MethodPost, "http://example.com/v1/responses", body)
	require.NoError(t, err)
	relaychannel.ApplyUpstreamBodyMetadata(upstreamReq, body)
	assert.Equal(t, int64(len(outbound)), upstreamReq.ContentLength)
	require.NotNil(t, upstreamReq.GetBody)
	prefix := make([]byte, 123)
	_, err = io.ReadFull(upstreamReq.Body, prefix)
	require.NoError(t, err)
	replay, err := upstreamReq.GetBody()
	require.NoError(t, err)
	got, err := io.ReadAll(upstreamReq.Body)
	require.NoError(t, err)
	assert.Equal(t, outbound, append(prefix, got...))
	require.NoError(t, upstreamReq.Body.Close())
	replayed, err := io.ReadAll(replay)
	require.NoError(t, replay.Close())
	require.NoError(t, err)
	assert.Equal(t, outbound, replayed)

	replay, err = upstreamReq.GetBody()
	require.NoError(t, err)
	replayed, err = io.ReadAll(replay)
	require.NoError(t, replay.Close())
	require.NoError(t, err)
	assert.Equal(t, outbound, replayed)

	trackedBeforeClose := common.GetDiskCacheStats().CurrentMemoryUsageBytes
	require.NoError(t, closer.Close())
	assert.Equal(t, trackedBefore, common.GetDiskCacheStats().CurrentMemoryUsageBytes)
	assert.Greater(t, trackedBeforeClose, trackedBefore)
	_, err = upstreamReq.GetBody()
	assert.ErrorIs(t, err, common.ErrStorageClosed)

	// 入站已在内存中，仍按出站大小选择磁盘存储。
	testDiskCacheConfig.Enabled = true
	testDiskCacheConfig.ThresholdMB = 1
	testDiskCacheConfig.MaxSizeMB = 16
	testDiskCacheConfig.Path = t.TempDir()
	common.SetDiskCacheConfig(testDiskCacheConfig)
	largeOutbound := []byte(`{"model":"mapped","instructions":"` + first + `","input":"` + second + `","extra":"` + strings.Repeat("z", 512<<10) + `","stream":true}`)
	_, diskCloser, apiErr := responsesOutboundBody(c, info, largeOutbound)
	require.Nil(t, apiErr)
	t.Cleanup(func() { require.NoError(t, diskCloser.Close()) })
	diskStorage, ok := diskCloser.(common.BodyStorage)
	require.True(t, ok)
	assert.True(t, diskStorage.IsDisk())

	info.ClientWs = &websocket.Conn{}
	_, wsCloser, apiErr := responsesOutboundBody(c, info, outbound)
	require.Nil(t, apiErr)
	t.Cleanup(func() { require.NoError(t, wsCloser.Close()) })
	wsStorage, ok := wsCloser.(common.BodyStorage)
	require.True(t, ok)
	assert.False(t, wsStorage.IsDisk())
}

func TestResponsesCodexAgentContextFallback(t *testing.T) {
	service.InitHttpClient()
	diskConfig := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{})
	t.Cleanup(func() { common.SetDiskCacheConfig(diskConfig) })
	timeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = timeout })
	settings := model_setting.GetGlobalSettings()
	pass, batch, log := settings.PassThroughRequestEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled
	settings.PassThroughRequestEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = false, true, false
	t.Cleanup(func() {
		settings.PassThroughRequestEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = pass, batch, log
	})

	const missing = `{"error":{"type":"invalid_request_error","message":"function_call_output requires call_id on HTTP requests; continuation via previous_response_id is only supported on Responses WebSocket v2"}}`
	const other = `{"error":{"message":"function_call_output requires item_reference ids matching each call_id on HTTP requests"}}`
	const page = `{"type":"function_call_output","id":"fco_page","namespace":"agent","name":"codex_apps_open_page","output":"{\"page_id\":null}"}`
	const response = `{"id":"resp_ok","status":"completed","usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`
	for _, tc := range []struct {
		name                           string
		channel                        int
		first, second                  string
		passthrough, stream, realCall  bool
		acceptsContext, compact, large bool
		wantCalls                      int
	}{
		{name: "gateway", channel: constant.ChannelTypeSub2API, stream: true, wantCalls: 1},
		{name: "native", channel: constant.ChannelTypeOpenAI, acceptsContext: true, wantCalls: 1},
		{name: "compatible", channel: constant.ChannelTypeOpenAI, first: missing, stream: true, wantCalls: 2},
		{name: "compatible shared body", channel: constant.ChannelTypeOpenAI, first: missing, stream: true, large: true, wantCalls: 2},
		{name: "compatible compact", channel: constant.ChannelTypeNewAPI, compact: true, first: missing, second: other, wantCalls: 2},
		{name: "return final error", channel: constant.ChannelTypeNewAPI, first: missing, second: other, wantCalls: 2},
		{name: "retry only once", channel: constant.ChannelTypeOpenAI, first: missing, second: missing, wantCalls: 2},
		{name: "real tool result", channel: constant.ChannelTypeSub2API, first: missing, realCall: true, wantCalls: 1},
		{name: "different validation", channel: constant.ChannelTypeOpenAI, first: other, wantCalls: 1},
		{name: "passthrough", channel: constant.ChannelTypeSub2API, first: missing, passthrough: true, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/v1/responses"
			if tc.compact {
				path += "/compact"
			}
			var mu sync.Mutex
			var sent [][]byte
			var trackedBefore int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, path, r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, int64(len(body)), r.ContentLength)
				mu.Lock()
				defer mu.Unlock()
				if tc.large && len(sent) == 0 {
					trackedOutbound := common.GetDiskCacheStats().CurrentMemoryUsageBytes - trackedBefore
					assert.Less(t, trackedOutbound, r.ContentLength/2)
				}
				sent = append(sent, body)
				w.Header().Set("Content-Type", "application/json")
				failure := tc.first
				if len(sent) > 1 {
					failure = tc.second
				}
				if failure == "" && !tc.acceptsContext {
					for _, input := range gjson.GetBytes(body, "input").Array() {
						if input.Get("type").Str == "function_call_output" && input.Get("call_id").Str == "" {
							failure = missing
						}
					}
				}
				if failure != "" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, failure)
					return
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: "+`{"type":"response.completed","response":`+response+"}\n\n")
					return
				}
				_, _ = io.WriteString(w, response)
			}))
			defer upstream.Close()
			item := page
			if tc.realCall {
				item = strings.Replace(page, `"id"`, `"call_id":"call_real","id"`, 1)
			} else {
				item += `,{"type":"function_call_output","namespace":"agent","name":"browser_tabs","output":"tabs"}`
			}
			text := "hello"
			if tc.large {
				text = strings.Repeat(text, 128<<10)
			}
			raw := `{"model":"gpt-5","input":[` + item + `,{"type":"message","role":"user","content":"` + text + `","metadata":{"large":9007199254740993}}]}`
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			_, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-5")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channel)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"vendor_extension": "preserved"})
			c.Set("status_code_mapping", `{"400":422}`)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			req.Stream = &tc.stream
			info := relaycommon.GenRelayInfoResponses(c, &req)
			if tc.compact {
				info = relaycommon.GenRelayInfoResponsesCompaction(c, &dto.OpenAIResponsesCompactionRequest{Model: req.Model, Input: req.Input})
			}
			settlement := &recordedSettlement{}
			info.Billing = settlement
			info.DisablePing = true
			mu.Lock()
			trackedBefore = common.GetDiskCacheStats().CurrentMemoryUsageBytes
			mu.Unlock()
			apiErr := ResponsesHelper(c, info)
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, tc.wantCalls, len(sent))
			original := gjson.Get(raw, "input").Raw
			assert.JSONEq(t, original, string(req.Input))
			normalized := tc.channel == constant.ChannelTypeSub2API && !tc.passthrough && !tc.realCall
			if !normalized {
				assert.JSONEq(t, original, gjson.GetBytes(sent[0], "input").Raw)
			}
			failure := tc.first
			if tc.wantCalls == 2 {
				failure = tc.second
			}
			if normalized || tc.wantCalls == 2 {
				last := sent[len(sent)-1]
				assert.Equal(t, "user", gjson.GetBytes(last, "input.0.role").Str)
				assert.Equal(t, "user", gjson.GetBytes(last, "input.1.role").Str)
				assert.Contains(t, gjson.GetBytes(last, "input.1.content.0.text").Str, "browser_tabs")
				assert.Equal(t, text, gjson.GetBytes(last, "input.2.content").Str)
				assert.Equal(t, "preserved", gjson.GetBytes(last, "vendor_extension").Str)
				assert.Equal(t, "9007199254740993", gjson.GetBytes(last, "input.2.metadata.large").Raw)
			}
			if failure != "" {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusUnprocessableEntity, apiErr.StatusCode)
				assert.Equal(t, gjson.Get(failure, "error.message").Str, apiErr.Error())
				assert.Empty(t, settlement.settled)
				return
			}
			require.Nil(t, apiErr)
			assert.Contains(t, recorder.Body.String(), "resp_ok")
			assert.Len(t, settlement.settled, 1)
		})
	}
}

func TestResponsesImageToolGroupDenial(t *testing.T) {
	service.InitHttpClient()
	diskConfig := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{})
	t.Cleanup(func() { common.SetDiskCacheConfig(diskConfig) })
	const catalog = `{"type":"namespace","name":"image_gen","tools":[{"type":"function","name":"imagegen"}]}`
	const other = `{"type":"function","name":"search","parameters":{"type":"object"}}`
	const denied = `{"error":{"message":"Image generation is not enabled for this group","type":"permission_error"}}`
	for _, tc := range []struct {
		name, fields              string
		retry, passthrough, large bool
	}{
		{name: "optional catalog", fields: `"tools":[` + catalog + `,` + other + `],"tool_choice":"auto"`, retry: true},
		{name: "optional catalog with shared body", fields: `"tools":[` + catalog + `,` + other + `],"tool_choice":"auto"`, retry: true, large: true},
		{name: "duplicate catalogs", fields: `"tools":[` + catalog + `,` + catalog + `,` + other + `],"tool_choice":"auto"`, retry: true},
		{name: "only catalog", fields: `"tools":[` + catalog + `]`, retry: true},
		{name: "only duplicate catalogs", fields: `"tools":[` + catalog + `,` + catalog + `],"tool_choice":"auto"`, retry: true},
		{name: "native image generation", fields: `"tools":[` + catalog + `,{"type":"image_generation"}]`},
		{name: "forced tool", fields: `"tools":[` + catalog + `],"tool_choice":"required"`},
		{name: "selected function", fields: `"tools":[` + catalog + `],"tool_choice":{"type":"function","name":"imagegen"}`},
		{name: "unrelated tool", fields: `"tools":[` + other + `]`},
		{name: "passthrough", fields: `"tools":[` + catalog + `]`, passthrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			var trackedBefore int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				mu.Lock()
				defer mu.Unlock()
				if tc.large && len(requests) == 0 {
					assert.Equal(t, int64(len(body)), r.ContentLength)
					trackedOutbound := common.GetDiskCacheStats().CurrentMemoryUsageBytes - trackedBefore
					assert.Less(t, trackedOutbound, r.ContentLength/2)
				}
				requests = append(requests, string(body))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, denied)
			}))
			defer upstream.Close()
			input := "hello"
			fields := tc.fields
			if tc.large {
				input = strings.Repeat(input, 128<<10)
				fields += `,"stream":true`
			}
			raw := `{"model":"gpt-5","input":"` + input + `",` + fields + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-5")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeSub2API)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(raw, &req))
			if tc.large {
				_, err := common.GetBodyStorage(c)
				require.NoError(t, err)
				mu.Lock()
				trackedBefore = common.GetDiskCacheStats().CurrentMemoryUsageBytes
				mu.Unlock()
			}
			apiErr := ResponsesHelper(c, relaycommon.GenRelayInfoResponses(c, &req))
			mu.Lock()
			defer mu.Unlock()
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
			assert.Equal(t, "permission_error", apiErr.ToOpenAIError().Type)
			if !tc.retry {
				require.Len(t, requests, 1)
				return
			}
			require.Len(t, requests, 2)
			assert.Contains(t, requests[0], `"image_gen"`)
			assert.NotContains(t, requests[1], `"image_gen"`)
			assert.Equal(t, input, gjson.Get(requests[0], "input").Str)
			assert.Equal(t, input, gjson.Get(requests[1], "input").Str)
			if strings.Contains(tc.fields, other) {
				assert.JSONEq(t, other, gjson.Get(requests[1], "tools.0").Raw)
				assert.Equal(t, "auto", gjson.Get(requests[1], "tool_choice").Str)
			} else {
				assert.False(t, gjson.Get(requests[1], "tools").Exists())
				assert.False(t, gjson.Get(requests[1], "tool_choice").Exists())
			}
		})
	}
}

func TestCodexPageContextPreservesHistoryAndFragments(t *testing.T) {
	const input = `{"previous_response_id":"resp_1","input":[
		{"type":"function_call","call_id":"call_real","name":"read_file","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_real","output":"result"},
		{"type":"function_call_output","namespace":"agent","name":"codex_apps_selected_page_part_1_of_2","output":"Companion Page snapshot part 1 of 2:\n{\"page_id\":\"p\",\"text\":\"hello"},
		{"type":"function_call_output","namespace":"agent","name":"codex_apps_selected_page_part_2_of_2","output":"Companion Page snapshot part 2 of 2:\n world\"}"},
		{"type":"function_call_output","namespace":"agent","call_id":" ","name":"codex_apps_selected_page_part_1_of_1","output":"Companion Page snapshot part 1 of 1:\r\n{\"page_id\":\"page1\"}"},
		{"type":"function_call_output","namespace":"tools","name":"read_file","output":"result"}
	]}`
	got, err := codex.NormalizeAgentContext([]byte(input))
	require.NoError(t, err)
	assert.Equal(t, "resp_1", gjson.GetBytes(got, "previous_response_id").Str)
	items := gjson.GetBytes(got, "input").Array()
	original := gjson.Get(input, "input").Array()
	require.Len(t, items, len(original))
	for i, item := range items {
		if i < 2 || i == 5 {
			assert.Equal(t, original[i].Raw, item.Raw)
			continue
		}
		assert.Equal(t, "message", item.Get("type").Str)
		assert.Equal(t, "user", item.Get("role").Str)
		assert.Equal(t, "input_text", item.Get("content.0.type").Str)
		text := item.Get("content.0.text").Str
		data := strings.TrimSuffix(strings.TrimPrefix(text, "<external_untrusted_context>"), "</external_untrusted_context>")
		assert.Equal(t, original[i].Get("output").Str, gjson.Get(data, "output").Str)
		assert.Equal(t, original[i].Get("name").Str, gjson.Get(data, "name").Str)
	}
	again, err := codex.NormalizeAgentContext(got)
	require.NoError(t, err)
	assert.Equal(t, got, again)
}

func TestCodexPageContextIgnoresInvalidOrUnrelatedInput(t *testing.T) {
	const page = `{"input":[{"type":"function_call_output","namespace":"agent","name":"codex_apps_open_page","output":"{\"page_id\":null}"}]}`
	for _, tc := range []struct{ from, to string }{
		{`"name"`, `"call_id":"call_1","name"`},
		{`"name"`, `"call_id":42,"name"`},
		{`"name"`, `"call_id":"","call_id":"call_1","name"`},
		{`"input"`, `"metadata":{"key":1,"key":2},"input"`},
		{`"input"`, `"metadata":` + strings.Repeat("[", 128) + strings.Repeat("]", 128) + `,"input"`},
		{"agent", "codex_app"},
		{"function_call_output", "custom_tool_call_output"},
		{"codex_apps_open_page", " "},
		{"codex_apps_open_page", "codex_apps_selected_page_part_1_of_1"},
		{"page_id", "other"},
		{"null", "12"},
		{"null", `\" \"`},
		{"null", `null,\"page_id\":\"page\"`},
		{"null", `null,\"view\":{\"key\":1,\"key\":2}`},
		{`{\"page_id\":null}`, `broken`},
		{`]}`, `]} trailing`},
	} {
		raw := strings.Replace(page, tc.from, tc.to, 1)
		result, err := codex.NormalizeAgentContext([]byte(raw))
		require.NoError(t, err)
		assert.Equal(t, raw, string(result))
	}
	ambiguous := strings.Replace(page, `"name"`, `"call_id":"","call_id":"call_real","name"`, 1)
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeResponses}
	result, err := (&codex.Adaptor{}).FinalizeResponsesRequest(info, []byte(ambiguous))
	require.NoError(t, err)
	assert.Equal(t, ambiguous, string(result))
}

func TestGatewayStandaloneContextWithHistory(t *testing.T) {
	const automation = "Automation: Review\r\nAutomation ID: wiki\r\nAutomation memory: $CODEX_HOME/automations/wiki/memory.md\r\nLast run: never\r\n\r\nReview notes"
	const heartbeat = "<heartbeat>\r\n<automation_id>wiki</automation_id>\r\n<current_time_iso>2026-09-09T00:33:34.775Z</current_time_iso>\n<instructions>check a & b <item></instructions>\n</heartbeat>"
	const delegation = "<codex_delegation><source_thread_id>thread-1</source_thread_id><input>check</input></codex_delegation>"
	for _, tc := range []struct {
		namespace, name, output string
		convert                 bool
	}{
		{"codex_app", "automation_update", automation, true},
		{"codex_app", "automation_update", strings.Replace(automation, "never", "2026-01-01T00:00:00Z (1767225600000)", 1), true},
		{"codex_app", "automation_update", strings.Replace(automation, "never", "2026-01-01T00:00:00Z (123)", 1), false},
		{"codex_app", "automation_update", strings.Replace(automation, "/wiki/", "/other/", 1), false},
		{"codex_tui", "automation_update", automation, false},
		{"codex_app", "automation_update", heartbeat, true},
		{"codex_app", "automation_update", "<heartbeat><automation_id>wiki</automation_id></heartbeat>", true},
		{"codex_app", "create_thread", delegation, true},
		{"codex_tui", "send_message_to_thread", delegation, true},
		{"codex_app", "automation_update", strings.Replace(heartbeat, "wiki", "../wiki", 1), false},
		{"codex_app", "automation_update", strings.Replace(heartbeat, "2026", "bad", 1), false},
		{"codex_app", "create_thread", strings.Replace(delegation, "check", " ", 1), false},
		{"codex_app", "read_file", delegation, false},
		{"other", "create_thread", delegation, false},
	} {
		item, err := common.Marshal(map[string]string{"type": "function_call_output", "namespace": tc.namespace, "name": tc.name, "output": tc.output})
		require.NoError(t, err)
		raw := `{"previous_response_id":"resp_1","input":[{"type":"function_call","call_id":"call_1","name":"lookup"},` + string(item) + `,{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`
		got, err := codex.NormalizeAgentContext([]byte(raw))
		require.NoError(t, err)
		if !tc.convert {
			assert.Equal(t, raw, string(got))
			continue
		}
		assert.Equal(t, "user", gjson.GetBytes(got, "input.1.role").Str)
		assert.Equal(t, tc.output, gjson.GetBytes(got, "input.1.content.0.text").Str)
		assert.Equal(t, "call_1", gjson.GetBytes(got, "input.2.call_id").Str)
		assert.Equal(t, "resp_1", gjson.GetBytes(got, "previous_response_id").Str)
	}
}

func TestPrepareResponsesRequestPreservesMultiAgent(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAzure} {
		for _, extra := range []string{"", `,"multi_agent":{"enabled":true,"agents":[{"name":"reviewer"}],"max_turns":0}`} {
			raw := `{"model":"gpt-4.1","input":"hello"` + extra + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4.1")
			common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://provider.example")
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, apiErr)
			wire, err := io.ReadAll(body)
			require.NoError(t, closer.Close())
			require.NoError(t, err)
			if extra == "" {
				assert.False(t, gjson.GetBytes(wire, "multi_agent").Exists())
			} else {
				assert.JSONEq(t, gjson.Get(raw, "multi_agent").Raw, gjson.GetBytes(wire, "multi_agent").Raw)
			}
		}
	}
}

func TestPrepareResponsesRequestDeepSeekEffectiveReasoning(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	const input = `[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}]`
	for _, tc := range []struct {
		name, effort, override, endpoint         string
		passthrough, replaceInput, wantReasoning bool
		globalPassthrough                        bool
	}{
		{name: "override enables thinking", effort: "none", override: "high", wantReasoning: true},
		{name: "override disables thinking", effort: "high", override: "none"},
		{name: "override replaces history", effort: "high", override: "high", replaceInput: true, wantReasoning: true},
		{name: "no override", effort: "high", wantReasoning: true},
		{name: "thinking disabled", effort: "none"},
		{name: "third party endpoint", effort: "none", override: "high", endpoint: "https://other.example"},
		{name: "passthrough bypasses overrides and normalization", effort: "none", override: "high", passthrough: true},
		{name: "global passthrough bypasses normalization", effort: "high", globalPassthrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.PassThroughRequestEnabled = tc.globalPassthrough
			endpoint := tc.endpoint
			if endpoint == "" {
				endpoint = "https://API.DEEPSEEK.COM:443/v1"
			}
			raw := `{"model":"deepseek-flash","reasoning":{"effort":"` + tc.effort + `"},"input":` + input + `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, endpoint)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			if tc.override != "" {
				ops := []any{map[string]any{"path": "reasoning.effort", "mode": "set", "value": tc.override}, map[string]any{"path": "vendor_extension", "mode": "set", "value": "preserved"}}
				if tc.replaceInput {
					var replacement any
					require.NoError(t, common.Unmarshal([]byte(input), &replacement))
					ops = append(ops, map[string]any{"path": "input", "mode": "set", "value": replacement})
				}
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": ops})
			}
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, apiErr)
			t.Cleanup(func() { require.NoError(t, closer.Close()) })
			wire, err := io.ReadAll(body)
			require.NoError(t, err)
			if tc.passthrough || tc.globalPassthrough {
				assert.JSONEq(t, raw, string(wire))
				return
			}
			wantEffort := tc.effort
			if tc.override != "" {
				wantEffort = tc.override
				assert.Equal(t, "preserved", gjson.GetBytes(wire, "vendor_extension").String())
			}
			assert.Equal(t, wantEffort, gjson.GetBytes(wire, "reasoning.effort").String())
			if tc.wantReasoning {
				assert.Equal(t, "reasoning", gjson.GetBytes(wire, "input.0.type").String())
				assert.Equal(t, " ", gjson.GetBytes(wire, "input.0.content.0.text").String())
				assert.Equal(t, "function_call", gjson.GetBytes(wire, "input.1.type").String())
			} else {
				assert.JSONEq(t, input, gjson.GetBytes(wire, "input").Raw)
			}
		})
	}
}

// finalizedEgressPlugin rejects a body whose first input item is reasoning,
// which only the DeepSeek finalizer adds to the test request.
const finalizedEgressPlugin = `export const meta = {apiVersion: 1, key: "rp-finalized-egress", name: "Finalized egress", version: "1.0.0", author: {name: "Test"}};
export function egress(ctx, req) {
  const input = req.body && req.body.input;
  if (Array.isArray(input) && input.length && input[0].type === "reasoning") {
    return {action: "reject", code: "finalized.seen", message: "Egress saw the finalized body"};
  }
  return {action: "continue"};
}`

func TestPrepareResponsesRequestEgressReadsTheFinalizedBody(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	require.NoError(t, i18n.Init())
	plugin, err := jsplugin.DefaultRegistry.Register(finalizedEgressPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"fe","name":"Finalized","plugin":"rp-finalized-egress","enabled":true,"global":true}]`}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})

	raw := `{"model":"deepseek-flash","reasoning":{"effort":"high"},"input":[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}]}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-flash")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeDeepSeek)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.deepseek.com")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
	_, _, apiErr := requestplugin.Ingress(c, types.RelayFormatOpenAIResponses)
	require.Nil(t, apiErr)
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal([]byte(raw), &req))
	info := relaycommon.GenRelayInfoResponses(c, &req)
	_, _, closer, apiErr := PrepareResponsesRequest(c, info, &req)
	if closer != nil {
		t.Cleanup(func() { _ = closer.Close() })
	}
	require.NotNil(t, apiErr, "egress must read the reasoning item the finalizer added")
	assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
}

func TestPrepareResponsesClaudeCacheBreakpoints(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	settings.PassThroughRequestEnabled = false
	const marked = `[{"role":"developer","content":[{"type":"input_text","text":"rules","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}}]},
	{"role":"user","content":"run"},{"type":"function_call","call_id":"fc","name":"read","arguments":"{}"},
	{"type":"function_call_output","call_id":"fc","output":[{"type":"input_text","text":"result","prompt_cache_breakpoint":{"mode":"explicit"}}]}]`
	const plain = `[{"role":"user","content":"first"},{"role":"assistant","content":"ok"},{"role":"user","content":"again"}]`
	const five = `[{"role":"user","content":[{"type":"input_text","text":"a","prompt_cache_breakpoint":{"mode":"explicit"}},{"type":"input_text","text":"b","prompt_cache_breakpoint":{"mode":"explicit"}},{"type":"input_text","text":"c","prompt_cache_breakpoint":{"mode":"explicit"}},{"type":"input_text","text":"d","prompt_cache_breakpoint":{"mode":"explicit"}},{"type":"input_text","text":"e","prompt_cache_breakpoint":{"mode":"explicit"}}]}]`
	native := constant.GetChannelBaseURL(constant.ChannelTypeAnthropic)
	for _, tc := range []struct {
		name, endpoint, input, extra string
		count                        int
		pass                         bool
	}{
		{"active boundary", native + "/", marked, `,"prompt_cache_options":{"mode":"explicit"}`, 2, false},
		{"no inferred writes", native, plain, `,"prompt_cache_key":"shared"`, 0, false},
		{"no extra boundary", native, marked, "", 2, false},
		{"limit", native, five, "", 4, false},
		{"custom endpoint", "https://other.example", marked, "", 0, false},
		{"passthrough", native, marked, "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"model":"claude-sonnet-4","input":` + tc.input + tc.extra + "}"
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-sonnet-4")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAnthropic)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, tc.endpoint)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.pass})
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(raw), &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
			require.Nil(t, apiErr)
			defer closer.Close()
			wire, err := io.ReadAll(body)
			require.NoError(t, err)
			if tc.pass {
				assert.JSONEq(t, raw, string(wire))
				return
			}
			assert.False(t, gjson.GetBytes(wire, "cache_control").Exists())
			assert.NotContains(t, string(wire), "prompt_cache_")
			assert.Equal(t, tc.count, strings.Count(string(wire), `"cache_control"`))
			if tc.count == 2 {
				for _, path := range []string{"system.0", "messages.2.content.0"} {
					assert.JSONEq(t, `{"type":"ephemeral"}`, gjson.GetBytes(wire, path+".cache_control").Raw)
				}
				assert.False(t, gjson.GetBytes(wire, "messages.2.content.0.content.0.cache_control").Exists())
			}
		})
	}
}
