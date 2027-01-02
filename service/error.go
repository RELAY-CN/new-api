package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: common.PublicErrorText(desc),
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(common.LogText("error: %s", text))
			text = "request to the upstream address failed"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.NewOpenAIError(fmt.Errorf("bad response status code %d", resp.StatusCode), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		// 部分 Responses 网关在 HTTP 错误 JSON 后追加失败事件，保留原始拒绝原因。
		if body, tail, ok := bytes.Cut(responseBody, []byte("event: response.failed")); ok &&
			(bytes.HasPrefix(tail, []byte("\n")) || bytes.HasPrefix(tail, []byte("\r\n"))) {
			errResponse = dto.GeneralErrorResponse{}
			err = common.Unmarshal(body, &errResponse)
		}
	}
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, common.LogText("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, common.LogText("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

// IsErrorEvent 仅识别协议错误，避免改写普通增量中的模型输出。
func IsErrorEvent(eventType string, data []byte) bool {
	switch eventType {
	case "error", "upstream_error", "response.failed", "response.error":
		return true
	case "response.done", "response.completed":
		return ojson.GetBytes(data, "response.error").Type != ojson.Null ||
			ojson.GetBytes(data, "response.status_details.error").Type != ojson.Null
	case "":
		// 原生响应和 Chat 分片可能没有 type，先快速排除无错误字段的响应。
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) && bytes.Contains(data, []byte(`"error"`)) {
			return ojson.GetBytes(data, "error").Type != ojson.Null || ojson.GetBytes(data, "type").Str == "error"
		}
	}
	return false
}

// UpstreamErrorEvent 只替换原始上游帧的错误文本，保留序列号精度和其他字段的原始编码。
func UpstreamErrorEvent(data []byte, upstreamURLs ...string) []byte {
	for _, path := range []string{"message", "error", "error.message", "response.error", "response.error.message", "response.status_details.error.message"} {
		value := ojson.GetBytes(data, path)
		if value.Type != ojson.String {
			continue
		}
		message := common.MaskSensitiveInfo(common.PublicErrorText(value.Str), upstreamURLs...)
		patched, err := ojson.SetBytes(data, path, types.ErrorMessage(message, true))
		if err != nil {
			// 无法替换时禁止回传未经脱敏的原文。
			common.SysError(common.LogText("failed to mask upstream error field %s: %s", path, err.Error()))
			return []byte(`{"type":"error","message":"[上游] Invalid error event"}`)
		}
		data = patched
	}
	return data
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

// TaskErrorWrapper masks the upstream addresses of the task channel in network
// errors; see common.MaskSensitiveInfo.
func TaskErrorWrapper(err error, code string, statusCode int, upstreamURLs ...string) *taskdto.TaskError {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(err.Error())
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(common.LogText("error: %s", common.MaskSensitiveInfo(err.Error(), upstreamURLs...)))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text, upstreamURLs...)
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:          code,
		Message:       text,
		StatusCode:    statusCode,
		UpstreamError: taskErrorCodeIsUpstream(code),
		Error:         err,
	}

	return taskError
}

func taskErrorCodeIsUpstream(code string) bool {
	switch code {
	case "do_request_failed", "fail_to_fetch_task", "read_response_body_failed", "image_generation_failed":
		return true
	default:
		return false
	}
}

// TaskErrorMessage applies the public source label after the task error has
// been sanitized. The label is kept out of the internal TaskError fields.
func TaskErrorMessage(taskErr *taskdto.TaskError) string {
	if taskErr == nil {
		return ""
	}
	return types.ErrorMessage(common.PublicErrorText(taskErr.Message), taskErr.UpstreamError)
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
// 保留原始 NewAPIError（含错误码、skipRetry 与 recordErrorLog 语义），
// 并在错误来源为本机时标记 LocalError，避免被任务重试和渠道错误处理误判为上游失败。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	cause := apiErr.Err
	if cause == nil {
		cause = errors.New(apiErr.Error())
	}
	return &taskdto.TaskError{
		Code:          string(apiErr.GetErrorCode()),
		Message:       common.PublicError(cause).Error(),
		StatusCode:    apiErr.StatusCode,
		LocalError:    RelayErrorSource(apiErr) == "local",
		UpstreamError: apiErr.IsUpstream(),
		Error:         apiErr,
	}
}
