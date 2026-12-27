package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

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
	storage, ok := closer.(common.BodyStorage)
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
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return body, closer, nil
}
