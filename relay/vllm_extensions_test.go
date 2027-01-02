package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTextHelperVLLMExtensions(t *testing.T) {
	service.InitHttpClient()
	force, timeout := constant.ForceStreamOption, constant.StreamingTimeout
	constant.ForceStreamOption, constant.StreamingTimeout = true, 30
	settings := model_setting.GetGlobalSettings()
	pass, batch, log := settings.PassThroughRequestEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled
	settings.PassThroughRequestEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = false, true, false
	t.Cleanup(func() {
		constant.ForceStreamOption, constant.StreamingTimeout = force, timeout
		settings.PassThroughRequestEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = pass, batch, log
	})

	const path, model = "/v1/chat/completions", "served-model"
	const request = `{"model":"served-model","messages":[{"role":"user","content":"hello"}]`
	const logprobs = `[null,{"42":{"logprob":-0.125,"rank":1,"decoded_token":"hello"}}]`
	const usage = `{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}`
	const response = `{"id":"chatcmpl-1","object":"chat.completion","model":"served-model","created":1,"prompt_logprobs":` + logprobs + `,"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop","prompt_logprobs":null}],"usage":` + usage + `}`
	const chunk = `{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"served-model","created":1,"choices":`
	const delta = `[{"index":0,"delta":{"content":"hi"}}]`
	const finish = `[{"index":0,"delta":{},"finish_reason":"stop"}]`
	const include = `"include_usage":true`
	const continuous = `"continuous_usage_stats":true`
	for _, tc := range []struct {
		name, promptLogprobs, options, wantOptions string
		stream, passthrough, unsupported           bool
		wantUsageFrames                            int
	}{
		{name: "value", promptLogprobs: "5"},
		{name: "explicit zero", promptLogprobs: "0", options: include},
		{name: "explicit null", promptLogprobs: "null"},
		{name: "omitted"},
		{name: "default stream options", stream: true, wantOptions: "{" + include + "}", wantUsageFrames: 1},
		{name: "explicit false", stream: true, options: include + `,"continuous_usage_stats":false`, wantOptions: `{"include_usage":true,"continuous_usage_stats":false}`, wantUsageFrames: 1},
		{name: "continuous usage", stream: true, options: include + "," + continuous, wantOptions: "{" + include + "," + continuous + "}", wantUsageFrames: 2},
		{name: "internal usage only", stream: true, options: `"include_usage":false,` + continuous, wantOptions: "{" + include + "}"},
		{name: "unsupported channel", stream: true, unsupported: true, options: `"include_usage":false,` + continuous},
		{name: "passthrough", stream: true, passthrough: true, options: `"include_usage":false,` + continuous, wantOptions: `{"include_usage":false,` + continuous + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, path, r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				captured <- body
				if !gjson.GetBytes(body, "stream").Bool() {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, response)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				includeUsage := gjson.GetBytes(body, "stream_options.include_usage").Bool()
				frameUsage := ""
				if includeUsage && gjson.GetBytes(body, "stream_options.continuous_usage_stats").Bool() {
					frameUsage = `,"usage":` + usage
				}
				_, _ = io.WriteString(w, "data: "+chunk+delta+frameUsage+"}\n\ndata: "+chunk+finish+"}\n\n")
				if includeUsage {
					_, _ = io.WriteString(w, "data: "+chunk+`[],"usage":`+usage+"}\n\n")
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()

			raw := request
			if tc.stream {
				raw += `,"stream":true`
			}
			if tc.options != "" {
				raw += `,"stream_options":{` + tc.options + `}`
			}
			if tc.promptLogprobs != "" {
				raw += `,"prompt_logprobs":` + tc.promptLogprobs
			}
			raw += "}"
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			channelType := constant.ChannelTypeVLLM
			if tc.unsupported {
				channelType = constant.ChannelTypeMistral
			}
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{ForceFormat: true, PassThroughBodyEnabled: tc.passthrough})
			common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{AdvancedCustom: common.GetAdvancedCustomPreset(channelType)})
			req, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAI)
			require.NoError(t, err)
			info := relaycommon.GenRelayInfoOpenAI(c, req)
			settlement := &recordedSettlement{}
			info.Billing, info.DisablePing = settlement, true
			require.Nil(t, TextHelper(c, info))
			assert.Len(t, settlement.settled, 1)
			select {
			case sent := <-captured:
				assert.Equal(t, tc.promptLogprobs, gjson.GetBytes(sent, "prompt_logprobs").Raw)
				sentOptions := gjson.GetBytes(sent, "stream_options").Raw
				if tc.wantOptions == "" {
					assert.Empty(t, sentOptions)
				} else {
					assert.JSONEq(t, tc.wantOptions, sentOptions)
				}
				if tc.passthrough {
					assert.Equal(t, raw, string(sent))
					assert.False(t, req.(*dto.GeneralOpenAIRequest).StreamOptions.IncludeUsage)
				}
			default:
				t.Fatal("上游未收到请求")
			}
			if !tc.stream {
				assert.JSONEq(t, logprobs, gjson.Get(recorder.Body.String(), "prompt_logprobs").Raw)
				assert.Equal(t, "null", gjson.Get(recorder.Body.String(), "choices.0.prompt_logprobs").Raw)
				return
			}
			var usageFrames, contentFrames, finishFrames, doneFrames int
			for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
				data, ok := strings.CutPrefix(line, "data: ")
				if !ok {
					continue
				}
				if data == "[DONE]" {
					doneFrames++
					continue
				}
				if gjson.Get(data, "choices.0.delta.content").Str == "hi" {
					contentFrames++
				}
				if gjson.Get(data, "choices.0.finish_reason").Str == "stop" {
					finishFrames++
				}
				if result := gjson.Get(data, "usage"); result.IsObject() {
					usageFrames++
					assert.Equal(t, int64(5), result.Get("total_tokens").Int())
				}
			}
			assert.Equal(t, tc.wantUsageFrames, usageFrames)
			assert.Equal(t, 1, contentFrames)
			assert.Equal(t, 1, finishFrames)
			assert.Equal(t, 1, doneFrames)
		})
	}
}
