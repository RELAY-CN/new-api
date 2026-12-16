package sub2api

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relay/channel/codex"
	"github.com/QuantumNous/new-api/relay/channel/newapi"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

type Adaptor struct {
	newapi.Adaptor
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil || (!strings.HasPrefix(request.Model, "gpt-") && !dto.IsOpenAIReasoningOModel(request.Model)) {
		return a.Adaptor.ConvertOpenAIRequest(c, info, request)
	}
	// GPT 历史经过上游 Chat 转换时，旧推理会被拼成可见正文。其他模型可能要求原样回传推理。
	for i := range request.Messages {
		msg := &request.Messages[i]
		if msg.Role != "assistant" {
			continue
		}
		msg.ReasoningContent = nil
		msg.Reasoning = nil
		if parts, ok := msg.Content.([]any); ok {
			msg.Content = slices.DeleteFunc(parts, func(part any) bool {
				block, _ := part.(map[string]any)
				return block["type"] == "thinking" || block["type"] == "reasoning"
			})
		}
	}
	return request, nil
}

// FinalizeResponsesRequest 在 HTTP 工具校验前处理附加上下文，原生 WebSocket 由上游续接。
func (a *Adaptor) FinalizeResponsesRequest(info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if info.ClientWs != nil || (info.RelayMode != relayconstant.RelayModeResponses && info.RelayMode != relayconstant.RelayModeResponsesCompact) {
		return body, nil
	}
	return codex.NormalizeAgentContext(body)
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
