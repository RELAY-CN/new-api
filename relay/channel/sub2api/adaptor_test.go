package sub2api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatReasoningHistory(t *testing.T) {
	const messages = `[{"role":"assistant","reasoning_content":"old","content":[{"type":"thinking","thinking":"plan"},{"type":"text","text":"answer","extra":42},{"type":"reasoning","text":"note"}],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"result"}]`
	for _, model := range []string{"gpt-5.5", "deepseek-v4"} {
		req := &dto.GeneralOpenAIRequest{Model: model}
		require.NoError(t, common.UnmarshalJsonStr(messages, &req.Messages))
		out, err := (&Adaptor{}).ConvertOpenAIRequest(nil, &relaycommon.RelayInfo{}, req)
		require.NoError(t, err)
		data, err := common.Marshal(out)
		require.NoError(t, err)
		items := gjson.GetBytes(data, "messages")
		if model == "deepseek-v4" {
			assert.JSONEq(t, messages, items.Raw)
			continue
		}
		assert.False(t, items.Get("0.reasoning_content").Exists())
		assert.JSONEq(t, `[{"type":"text","text":"answer","extra":42}]`, items.Get("0.content").Raw)
		assert.Equal(t, "call_1", items.Get("0.tool_calls.0.id").Str)
		assert.Equal(t, "result", items.Get("1.content").Str)
	}
}

func TestGatewayThinkingInContent(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const message = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"<thinking>plan</thinking>\nanswer"}]}`
	const response = `{"id":"resp_1","status":"completed","output":[` + message + `,{"type":"reasoning","summary":[{"type":"summary_text","text":"summary"}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5},"extension":9007199254740993}`
	for _, tc := range []struct {
		name                                 string
		responses, stream, thinkingToContent bool
		body                                 string
	}{
		{name: "chat", body: `{"choices":[{"index":0,"message":{"role":"assistant","content":"<thinking>plan</thinking>\nanswer","extra":9007199254740993}},{"index":1,"message":{"role":"assistant","content":"example <thinking>code</thinking>"}},{"index":2,"message":{"role":"assistant","reasoning_content":"summary","content":"<think>plan</think>ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`},
		{name: "opt in", thinkingToContent: true, body: `{"choices":[{"message":{"content":"<thinking>plan</thinking>answer"}}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`},
		{name: "responses", responses: true, body: response},
		{name: "chat stream", stream: true, body: strings.Join([]string{
			`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"<thi"}},{"index":1,"delta":{"content":"<th"}}]}`,
			`data: {"choices":[{"index":1,"delta":{"content":"read>"}},{"index":0,"delta":{"content":"nking>pla"}}]}`,
			`data: {"choices":[{"index":0,"delta":{"content":"n</thin"}}]}`,
			`data: {"choices":[{"index":0,"delta":{"content":"king>\n<thi"}}]}`,
			`data: {"choices":[{"index":0,"delta":{"content":"nk>2</think>\nanswer","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"<think>arg</think>"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`,
			"data: [DONE]", "",
		}, "\n\n")},
		{name: "responses stream", responses: true, stream: true, body: strings.Join([]string{
			`data: {"type":"response.output_text.delta","output_index":0,"delta":"<thi"}`,
			`data: {"type":"response.output_text.delta","output_index":1,"delta":"hello"}`,
			`data: {"type":"response.output_text.delta","output_index":0,"delta":"nking>plan</th"}`,
			`data: {"type":"response.output_text.delta","output_index":0,"delta":"inking>\nanswer"}`,
			`data: {"type":"response.output_text.done","text":"<thinking>plan</thinking>\nanswer"}`,
			`data: {"type":"response.content_part.done","part":{"type":"output_text","text":"<thinking>plan</thinking>\nanswer"}}`,
			`data: {"type":"response.output_item.done","item":` + message + `}`,
			`data: {"type":"response.completed","response":` + response + `}`, "",
		}, "\n\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSub2API, UpstreamModelName: "gpt-5"},
				RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
				IsStream: tc.stream, DisablePing: true, ShouldIncludeUsage: true,
			}
			if tc.responses {
				info.RelayFormat, info.RelayMode = types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			}
			info.ChannelSetting.ThinkingToContent = tc.thinkingToContent
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}
			adaptor := &Adaptor{}
			adaptor.Init(info)
			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			assert.Equal(t, 5, usage.(*dto.Usage).TotalTokens)
			got := recorder.Body.String()
			switch {
			case tc.thinkingToContent:
				assert.JSONEq(t, tc.body, got)
			case tc.responses:
				assert.NotContains(t, got, "plan")
				assert.Contains(t, got, "summary")
				assert.Contains(t, got, "9007199254740993")
				if tc.stream {
					assert.Equal(t, 5, strings.Count(got, `"answer"`))
					assert.Contains(t, got, `"delta":"hello"`)
				} else {
					assert.Equal(t, "answer", gjson.Get(got, "output.0.content.0.text").Str)
				}
			case tc.stream:
				var content [2]string
				var reasoning string
				for line := range strings.SplitSeq(got, "\n") {
					for _, choice := range gjson.Get(strings.TrimPrefix(line, "data: "), "choices").Array() {
						content[choice.Get("index").Int()] += choice.Get("delta.content").Str
						reasoning += choice.Get("delta.reasoning_content").Str
					}
				}
				assert.Equal(t, [2]string{"answer", "<thread>"}, content)
				assert.Equal(t, "plan2", reasoning)
				assert.Contains(t, got, `"finish_reason":"tool_calls"`)
				assert.Contains(t, got, `"arguments":"<think>arg</think>"`)
			default:
				assert.Equal(t, "answer", gjson.Get(got, "choices.0.message.content").Str)
				assert.Equal(t, "plan", gjson.Get(got, "choices.0.message.reasoning_content").Str)
				assert.Equal(t, "9007199254740993", gjson.Get(got, "choices.0.message.extra").Raw)
				assert.Equal(t, "example <thinking>code</thinking>", gjson.Get(got, "choices.1.message.content").Str)
				assert.Equal(t, "ok", gjson.Get(got, "choices.2.message.content").Str)
				assert.Equal(t, "summary", gjson.Get(got, "choices.2.message.reasoning_content").Str)
			}
		})
	}
}

func TestGatewayChatFinalDeltaWithoutUsage(t *testing.T) {
	timeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = timeout })
	for _, tc := range []struct{ text, answer, reasoning string }{
		{"<thi", "<thi", ""},
		{"<thinking>plan</thi", "", "plan</thi"},
		{"<thinking>plan</thinking>\n<th", "<th", "plan"},
	} {
		content, err := common.Marshal(tc.text)
		require.NoError(t, err)
		body := "data: " + `{"choices":[{"index":0,"delta":{"content":` + string(content) + `}}]}` + "\n\n" +
			"data: " + `{"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}` + "\n\ndata: [DONE]\n\n"
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSub2API, UpstreamModelName: "gpt-5"},
			RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
			IsStream: true, DisablePing: true, ShouldIncludeUsage: false,
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		adaptor := &Adaptor{}
		adaptor.Init(info)
		usage, apiErr := adaptor.DoResponse(c, resp, info)
		require.Nil(t, apiErr)
		assert.Equal(t, 5, usage.(*dto.Usage).TotalTokens)
		var answer, reasoning string
		for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
			delta := gjson.Get(strings.TrimPrefix(line, "data: "), "choices.0.delta")
			answer += delta.Get("content").Str
			reasoning += delta.Get("reasoning_content").Str
		}
		assert.Equal(t, tc.answer, answer)
		assert.Equal(t, tc.reasoning, reasoning)
	}
}

func TestGetRequestURLAlphaSearch(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeSub2API,
			ChannelBaseUrl: "https://sub2api.example",
		},
		RequestURLPath: "/v1/alpha/search",
		RelayMode:      relayconstant.RelayModeAlphaSearch,
	}

	url, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://sub2api.example/v1/alpha/search", url)
}

func TestAdaptorInheritsNewAPIResponsesCompactSupport(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeSub2API,
			ChannelBaseUrl: "https://sub2api.example",
		},
		RequestURLPath: "/v1/responses/compact",
		RelayMode:      relayconstant.RelayModeResponsesCompact,
	}

	url, err := adaptor.GetRequestURL(info)

	require.NoError(t, err)
	assert.Equal(t, "https://sub2api.example/v1/responses/compact", url)
	assert.Equal(t, "sub2api", adaptor.GetChannelName())
	assert.Empty(t, adaptor.GetModelList())
}

func TestConvertClaudeRequestPreservesAdaptiveThinkingForCompatibleModel(t *testing.T) {
	adaptor := &Adaptor{}
	maxTokens := uint(8192)
	temperature := 0.2
	topP := 0.99
	request := &dto.ClaudeRequest{
		Model:        "gpt-5.6-sol",
		MaxTokens:    &maxTokens,
		Temperature:  &temperature,
		TopP:         &topP,
		Thinking:     &dto.Thinking{Type: "adaptive", Display: "summarized"},
		OutputConfig: json.RawMessage(`{"effort":"xhigh","provider_option":true}`),
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "hello"},
		},
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.6-sol",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeSub2API,
		},
	}

	converted, err := adaptor.ConvertClaudeRequest(nil, info, request)

	require.NoError(t, err)
	assert.Same(t, request, converted)
	require.NotNil(t, request.Thinking)
	assert.Equal(t, "adaptive", request.Thinking.Type)
	assert.Equal(t, "summarized", request.Thinking.Display)
	assert.JSONEq(t, `{"effort":"xhigh","provider_option":true}`, string(request.OutputConfig))
	assert.Same(t, &temperature, request.Temperature)
	assert.Same(t, &topP, request.TopP)
	assert.Equal(t, "xhigh", info.ReasoningEffort)
	assert.Equal(t, "gpt-5.6-sol", info.UpstreamModelName)
}
