package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/codex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// PrepareResponsesRequest applies the same model, conversion and channel rules
// for HTTP and WebSocket requests. The caller closes closer after the attempt;
// passthrough bodies remain owned by the incoming request's BodyStorage.
// The returned adaptor retains route/conversion state for DoRequest/DoResponse.
func PrepareResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) (relaychannel.Adaptor, common.ReplayableBody, io.Closer, *types.NewAPIError) {
	info.InitChannelMeta(c)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact &&
		!common.SupportsResponsesCompact(info.ChannelType, info.ApiType) {
		return nil, nil, nil, types.NewErrorWithStatusCode(
			fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	if req == nil {
		return nil, nil, nil, types.NewErrorWithStatusCode(errors.New("missing responses request"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	passThrough := model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled
	// 透传仅映射副本上的模型名，不修改原始输入和嵌套字段。
	snapshot := *req
	request := &snapshot
	if !passThrough {
		var err error
		request, err = common.DeepCopy(req)
		if err != nil {
			return nil, nil, nil, types.NewError(fmt.Errorf("failed to copy responses request: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return nil, nil, nil, types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	if passThrough {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		if apiErr := requestplugin.PassThrough(c, info, storage); apiErr != nil {
			return nil, nil, nil, apiErr
		}
		body := common.NewReplayableBodyReader(storage)
		return adaptor, body, io.NopCloser(body), nil
	}

	convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
	if err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	jsonData, err := common.Marshal(convertedRequest)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, apiErr := requestplugin.Outbound(c, info, jsonData)
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, nil, newAPIErrorFromParamOverride(err)
		}
	}
	jsonData, err = normalizeResponsesMessageTypes(info, jsonData)
	if err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}
	if finalizer, ok := adaptor.(relaychannel.ResponsesRequestFinalizer); ok {
		jsonData, err = finalizer.FinalizeResponsesRequest(info, jsonData)
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
	}
	body, closer, apiErr := responsesOutboundBody(c, info, jsonData)
	if apiErr != nil {
		return nil, nil, nil, apiErr
	}
	return adaptor, body, closer, nil
}

// normalizeResponsesMessageTypes 为要求显式类型的上游补齐普通消息，保留其余输入项的原始编码。
func normalizeResponsesMessageTypes(info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	switch info.GetFinalRequestRelayFormat() {
	case types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
	default:
		return body, nil
	}

	var input ojson.Result
	for key, value := range ojson.GetBytesNoCopy(body, "@this").All() {
		if key.Str == "input" {
			input = value
		}
	}
	if !input.IsArray() {
		return body, nil
	}

	var normalized []byte
	start := 0
	for item := range input.Values() {
		if !item.IsObject() {
			continue
		}
		var role, kind ojson.Result
		// 按常见 JSON 解码器的规则，用最后一个同名字段判断消息类型。
		for key, value := range item.All() {
			switch key.Str {
			case "role":
				role = value
			case "type":
				kind = value
			}
		}
		if kind.Type != ojson.Null && (kind.Type != ojson.String || strings.TrimSpace(kind.Str) != "") {
			continue
		}
		switch role.Str {
		case "user", "assistant", "system", "developer":
		default:
			continue
		}
		doc := ojson.NewDocString(item.Raw)
		if err := relaycommon.SetJSONMember(doc, "", "type", "message"); err != nil {
			return nil, err
		}
		if normalized == nil {
			normalized = make([]byte, 0, len(body))
		}
		normalized = doc.AppendTo(append(normalized, body[start:item.Index]...))
		start = item.Index + len(item.Raw)
	}
	if normalized == nil {
		return body, nil
	}
	return append(normalized, body[start:]...), nil
}

func prepareResponsesFallback(c *gin.Context, info *relaycommon.RelayInfo, closer io.Closer, rejection *types.NewAPIError) (common.ReplayableBody, io.Closer, *types.NewAPIError) {
	var normalize func([]byte) ([]byte, error)
	switch {
	case rejection.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(rejection.Error()), "function_call_output requires call_id"):
		normalize = codex.NormalizeAgentContext
	case isResponsesImageGroupPermissionDenial(info, rejection):
		normalize = codex.WithoutOptionalImageTool
	default:
		return nil, nil, nil
	}
	// 只有转换后的请求持有独立的出站存储。透传使用客户端存储，不允许改写。
	storage, ok := closer.(interface{ Bytes() ([]byte, error) })
	format := info.GetFinalRequestRelayFormat()
	if !ok || info.ClientWs != nil || service.RelayOutputStarted(c) || c.Request.Context().Err() != nil ||
		(info.RelayMode != relayconstant.RelayModeResponses && info.RelayMode != relayconstant.RelayModeResponsesCompact) ||
		(format != types.RelayFormatOpenAIResponses && format != types.RelayFormatOpenAIResponsesCompaction) {
		return nil, nil, nil
	}
	// 重读实际发出的请求，保留模型映射、出站插件和参数覆盖的结果。
	raw, err := storage.Bytes()
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	normalized, err := normalize(raw)
	if err != nil {
		return nil, nil, newConvertRequestFailedError(c, info, err)
	}
	if bytes.Equal(raw, normalized) {
		return nil, nil, nil
	}
	return responsesOutboundBody(c, info, normalized)
}

func isResponsesImageGroupPermissionDenial(info *relaycommon.RelayInfo, rejection *types.NewAPIError) bool {
	return info != nil && rejection != nil && info.RelayMode == relayconstant.RelayModeResponses &&
		rejection.StatusCode == http.StatusForbidden && rejection.Error() == "Image generation is not enabled for this group" &&
		rejection.ToOpenAIError().Type == "permission_error"
}

func responsesOutboundBody(c *gin.Context, info *relaycommon.RelayInfo, jsonData []byte) (common.ReplayableBody, io.Closer, *types.NewAPIError) {
	// 每次发送前都按实际请求体执行出站检查。
	if apiErr := requestplugin.Egress(c, info, jsonData); apiErr != nil {
		return nil, nil, apiErr
	}
	logger.LogDebug(c, "requestBody: %s", jsonData)
	if info.IsStream && info.ClientWs == nil {
		if body, closer, ok := sharedResponsesOutboundBody(c, jsonData); ok {
			return body, closer, nil
		}
	}

	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return body, closer, nil
}

const (
	responsesBodySharingThreshold = 512 << 10
	responsesBodySharingChunkMin  = 1 << 10
)

// sharedResponsesOutboundBody 只借用不可变的内存入站正文，避免流式请求在等待响应时同时保留整份改写正文。
func sharedResponsesOutboundBody(c *gin.Context, jsonData []byte) (common.ReplayableBody, io.Closer, bool) {
	if len(jsonData) < responsesBodySharingThreshold || common.ShouldUseDiskCache(int64(len(jsonData))) {
		return nil, nil, false
	}
	value, exists := c.Get(common.KeyBodyStorage)
	storage, ok := value.(common.BodyStorage)
	if !exists || !ok || storage.IsDisk() || storage.Size() < responsesBodySharingThreshold {
		return nil, nil, false
	}
	base, err := storage.Bytes()
	if err != nil || len(base) < responsesBodySharingThreshold {
		return nil, nil, false
	}

	parts, ownedBytes, ok := responsesBodyParts(base, jsonData)
	if !ok {
		return nil, nil, false
	}
	body, closer := common.NewSegmentedBody(parts, int64(len(jsonData)), ownedBytes)
	return body, closer, true
}

// responsesBodyParts 仅按原顺序复用逐字节相同的长字符串，并复制较短的出站片段释放整份临时编码缓冲。
func responsesBodyParts(base, body []byte) (net.Buffers, int64, bool) {
	if bytes.Equal(base, body) {
		return net.Buffers{base}, 0, true
	}

	var parts net.Buffers
	sharedBytes := 0
	baseOffset, gap, position := 0, 0, 0
	for position < len(body) {
		quote := bytes.IndexByte(body[position:], '"')
		if quote < 0 {
			break
		}
		start := position + quote + 1
		end := start
		for {
			quote = bytes.IndexByte(body[end:], '"')
			if quote < 0 {
				end = len(body)
				break
			}
			end += quote
			backslashes := 0
			for i := end - 1; i >= start && body[i] == '\\'; i-- {
				backslashes++
			}
			if backslashes%2 == 0 {
				break
			}
			end++
		}
		if end >= len(body) {
			break
		}

		if end-start >= responsesBodySharingChunkMin {
			chunk := body[start:end]
			match := bytes.Index(base[baseOffset:], chunk)
			if match < 0 {
				break
			}
			match += baseOffset
			parts = append(parts, body[gap:start], base[match:match+len(chunk)])
			sharedBytes += len(chunk)
			baseOffset = match + len(chunk)
			gap = end
		}
		position = end + 1
	}

	ownedBytes := len(body) - sharedBytes
	if sharedBytes < ownedBytes {
		return nil, 0, false
	}
	parts = append(parts, body[gap:])
	for i := 0; i < len(parts); i += 2 {
		parts[i] = bytes.Clone(parts[i])
	}
	return parts, int64(ownedBytes), true
}
