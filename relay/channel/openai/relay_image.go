package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// OpenaiImageHandler handles non-streaming OpenAI image responses
// (generations/edits), returning the parsed usage for billing.
func OpenaiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		if info.IsChatToImage() {
			return nil, invalidChatImageResponse(c)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	var usageResp dto.SimpleResponse
	err = common.Unmarshal(responseBody, &usageResp)
	if err != nil {
		if info.IsChatToImage() {
			return nil, invalidChatImageResponse(c)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := usageResp.GetOpenAIError(); oaiError != nil {
		if info.IsChatToImage() {
			return nil, types.WithOpenAIError(*oaiError, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		if oaiError.Type != "" {
			return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
		}
	}

	info.UpdateImageCount(openaiImageResponseCount(responseBody))
	if author := info.SVGAuthor; author != nil {
		var usage relaycommon.SVGAuthorUsage
		raw := ojson.GetBytesNoCopy(responseBody, "svg_usage")
		if raw.IsObject() && common.UnmarshalJsonStr(raw.Raw, &usage) == nil &&
			usage.InputTokens != nil && *usage.InputTokens >= 0 && usage.OutputTokens != nil && *usage.OutputTokens >= 0 &&
			usage.ReasoningTokens >= 0 && usage.ReasoningTokens <= *usage.OutputTokens {
			// 推理 token 已包含在输出中；响应模型名只作诊断，不参与定价。
			usage.TotalTokens = int64(*usage.InputTokens) + int64(*usage.OutputTokens)
			author.Usage = &usage
		} else {
			logger.LogWarn(c, common.LogText("SVG response missing valid author token usage"))
		}
	}

	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)
	if info.IsChatToImage() {
		if err := writeChatImages(c, info, responseBody, &usageResp.Usage); err != nil {
			return nil, err
		}
	} else {
		service.IOCopyBytesGracefully(c, resp, responseBody)
	}
	return &usageResp.Usage, nil
}

// 上游已返回成功状态，即使结果损坏也不能重试，以免重复生图。
func invalidChatImageResponse(c *gin.Context) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayInvalidImageResponse)), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

// Chat 客户端从 message.images 或 delta.images 读取 data URI。先准备全部图片，避免写出半截成功响应。
func writeChatImages(c *gin.Context, info *relaycommon.RelayInfo, body []byte, usage *dto.Usage) *types.NewAPIError {
	images := chatImageParts(c, body)
	if len(images) == 0 {
		return invalidChatImageResponse(c)
	}
	id, model := helper.GetResponseID(c), info.OriginModelName
	created := ojson.GetBytes(body, "created").Int()
	if created == 0 {
		created = time.Now().Unix()
	}
	info.SetFirstResponseTime()
	if !info.IsStream {
		message := gin.H{"role": "assistant", "content": "", "images": images}
		encoded, err := common.Marshal(gin.H{
			"id": id, "object": "chat.completion", "created": created, "model": model, "usage": usage,
			"choices": []gin.H{{"index": 0, "message": message, "finish_reason": "stop"}},
		})
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
		}
		c.Data(http.StatusOK, "application/json", encoded)
		return nil
	}

	helper.SetEventStreamHeaders(c)
	info.StreamStatus = relaycommon.NewStreamStatus()
	var err error
	for i := range images {
		// RikkaHub 会把连续的图片增量拼接为同一张图，换行将多张图片分隔开。
		if i > 0 {
			separator := helper.GenerateStartEmptyResponse(id, created, model, nil)
			separator.Choices[0].Delta.Role = ""
			separator.Choices[0].Delta.Content = common.GetPointer("\n")
			if err = helper.ObjectData(c, separator); err != nil {
				break
			}
		}
		delta := gin.H{"images": images[i : i+1]}
		if i == 0 {
			delta["role"] = "assistant"
		}
		err = helper.ObjectData(c, gin.H{
			"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
			"choices": []gin.H{{"index": 0, "delta": delta, "finish_reason": nil}},
		})
		if err != nil {
			break
		}
		info.ReceivedResponseCount++
	}
	if err == nil {
		err = helper.ObjectData(c, helper.GenerateStopResponse(id, created, model, "stop"))
	}
	if err == nil && info.ShouldIncludeUsage && service.ValidUsage(usage) {
		err = helper.ObjectData(c, helper.GenerateFinalUsageResponse(id, created, model, *usage))
	}
	if err == nil {
		err = helper.StringData(c, "[DONE]")
	}
	if err != nil {
		// 上游已完成生成，客户端断开也要结算，不能触发重复生成。
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
	} else {
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	}
	return nil
}

func chatImageParts(c *gin.Context, body []byte) []dto.MediaContent {
	// 某些上游将同一张图的 URL 和 Base64 分到两项。按原生图片计数规则优先取完整的一组。
	var encoded, urls []string
	for _, item := range ojson.GetBytesNoCopy(body, "data").Array() {
		if openaiImageDataHasField(item, "b64_json") {
			encoded = append(encoded, item.Get("b64_json").String())
		}
		if openaiImageDataHasField(item, "url") {
			urls = append(urls, item.Get("url").String())
		}
	}
	if max(len(urls), len(encoded)) > dto.MaxImageN {
		return nil
	}
	payloads := encoded
	useURL := len(urls) > len(encoded)
	if useURL {
		payloads = urls
	}
	images := make([]dto.MediaContent, 0, len(payloads))
	for _, value := range payloads {
		// 只有 url 字段能触发受保护的下载，图片格式以实际内容为准。
		var source types.FileSource = types.NewBase64FileSource(value, "")
		if useURL && !strings.HasPrefix(value, "data:image/") {
			source = types.NewURLFileSource(value)
		}
		_, kind, err := service.GetImageConfig(c, source)
		if err != nil {
			return nil
		}
		data, _, err := service.GetBase64Data(c, source)
		if err != nil {
			return nil
		}
		url := "data:image/" + kind + ";base64," + data
		images = append(images, dto.MediaContent{Type: dto.ContentTypeImageURL, ImageUrl: &dto.MessageImageUrl{Url: url}})
	}
	return images
}

// openaiImageResponseCount counts billable images in an OpenAI-format image
// response body. An object-shaped data is one image when it carries url or
// b64_json. For arrays the count is the larger of the url-bearing and the
// b64_json-bearing entry counts: a standard response uses one response_format
// so this equals the entry count, an upstream that splits one image into a url
// entry and a b64_json entry bills once, and entries without any image payload
// bill nothing. A zero result leaves the requested quantity in place because
// UpdateImageCount ignores non-positive counts.
func openaiImageResponseCount(responseBody []byte) int64 {
	data := ojson.GetBytesNoCopy(responseBody, "data")
	if data.IsObject() {
		if openaiImageDataHasField(data, "url") || openaiImageDataHasField(data, "b64_json") {
			return 1
		}
		return 0
	}
	if !data.IsArray() {
		return 0
	}
	var urls, b64s int64
	data.ForEach(func(_, item ojson.Result) bool {
		if openaiImageDataHasField(item, "url") {
			urls++
		}
		if openaiImageDataHasField(item, "b64_json") {
			b64s++
		}
		return true
	})
	return max(urls, b64s)
}

// openaiImageDataHasField reports whether an image data entry carries a
// non-empty string value for field.
func openaiImageDataHasField(item ojson.Result, field string) bool {
	value := item.Get(field)
	return value.Type == ojson.String && value.Raw != `""`
}

// normalizeOpenAIUsage maps the OpenAI Images usage shape (input_tokens /
// output_tokens / input_tokens_details / output_tokens_details) onto the
// canonical prompt/completion fields. It is used only on the OpenAI image
// relay paths (generations/edits, streaming and non-streaming): the image
// API never returns prompt_tokens / completion_tokens, so the overwrite (=)
// semantics here are equivalent to the previous additive (+=) behavior while
// avoiding any future double-counting if both field sets are ever populated.
// Do not reuse this on chat/embedding paths without revisiting the overwrite
// semantics.
func normalizeOpenAIUsage(usage *dto.Usage) {
	if usage == nil {
		return
	}
	if usage.InputTokens != 0 {
		usage.PromptTokens = usage.InputTokens
	}
	if usage.OutputTokens != 0 {
		usage.CompletionTokens = usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		usage.PromptTokensDetails = usage.InputTokensDetails.Clone()
	}
	if usage.OutputTokensDetails != nil {
		usage.CompletionTokenDetails = *usage.OutputTokensDetails
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
}

func OpenaiImageStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid image stream response"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return OpenaiImageHandler(c, info, resp)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		return openaiImageJSONAsStreamHandler(c, info, resp)
	}
	// Reuse the shared streaming engine (helper.StreamScannerHandler) so the
	// image streaming path gets the same ping keepalive, streaming-timeout
	// watchdog, client-disconnect detection, panic recovery and goroutine
	// cleanup as every other relay stream. The scanner delivers only the
	// "data:" payload, so the SSE "event:" line is rebuilt from the JSON "type"
	// field (real OpenAI image events keep event == type).
	usage := &dto.Usage{}
	var lastStreamData []byte
	var completedImages int64

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		raw := common.StringToByteSlice(data)
		lastStreamData = raw
		if isOpenAIImageStreamErrorEvent(raw) {
			// Record the error as a soft error; the scanner drives the final
			// EndReason. HasErrors() flags the failure for logging/handling.
			sr.Error(fmt.Errorf("%s", extractOpenAIImageStreamErrorMessage(raw)))
			raw = service.UpstreamErrorEvent(raw, common.UpstreamAddresses(c)...)
		}
		var chunk struct {
			Type  string    `json:"type"`
			Usage dto.Usage `json:"usage"`
		}
		if err := common.Unmarshal(raw, &chunk); err == nil {
			normalizeOpenAIUsage(&chunk.Usage)
			if service.ValidUsage(&chunk.Usage) {
				usage = &chunk.Usage
			}
			if chunk.Type == "image_generation.completed" || chunk.Type == "image_edit.completed" {
				completedImages++
			}
		}
		if err := writeOpenaiImageStreamChunk(c, raw); err != nil {
			sr.Stop(err)
		}
	})

	// StreamScannerHandler consumes the upstream [DONE]; re-emit it so the
	// client still receives a terminal data: [DONE].
	if info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone {
		helper.Done(c)
	}

	applyUsagePostProcessing(info, usage, lastStreamData)
	// Only trust completedImages when upstream finished the stream (done/eof).
	// On client-side aborts (client_gone, or handler_stop from a failed client
	// write) the counter undercounts what upstream actually generated and
	// charged, so keep the requested n — otherwise a client could pay for one
	// image by disconnecting right after the first completed event. The abort
	// guard only blocks lowering the charge: if completed events already
	// exceed the recorded n, bill the higher actual count regardless.
	if info.StreamStatus != nil {
		upstreamFinished := info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone ||
			info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF
		if upstreamFinished || completedImages > int64(info.RequestedImageCount()) {
			info.UpdateImageCount(completedImages)
		}
	}
	return usage, nil
}

// writeOpenaiImageStreamChunk rebuilds the SSE frame for an image stream chunk:
// it emits an "event:" line derived from the JSON "type" field (when present)
// followed by the verbatim "data:" payload, mirroring helper.ResponseChunkData.
func writeOpenaiImageStreamChunk(c *gin.Context, data []byte) error {
	var payload struct {
		Type string `json:"type"`
	}
	_ = common.Unmarshal(data, &payload)
	if eventName := strings.TrimSpace(payload.Type); eventName != "" {
		return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventName}, string(data))
	}
	return helper.StringData(c, string(data))
}

// isOpenAIImageStreamErrorEvent detects upstream error chunks by JSON content
// only ("type" of error/upstream_error, or a non-empty "error" field). The SSE
// "event:" line is not available here: StreamScannerHandler delivers only the
// "data:" payload. A payload carrying just a "message" key is deliberately NOT
// treated as an error to avoid false positives.
func isOpenAIImageStreamErrorEvent(data []byte) bool {
	if !json.Valid(data) {
		return false
	}
	var payload struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return false
	}
	payloadType := strings.ToLower(strings.TrimSpace(payload.Type))
	return payloadType == "error" || payloadType == "upstream_error" || len(payload.Error) > 0
}

func extractOpenAIImageStreamErrorMessage(data []byte) string {
	if len(data) == 0 || !json.Valid(data) {
		return "upstream image stream returned error event"
	}
	var payload struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return "upstream image stream returned error event"
	}
	if msg := strings.TrimSpace(payload.Message); msg != "" {
		return msg
	}
	if len(payload.Error) > 0 {
		var nested struct {
			Message string `json:"message"`
		}
		if err := common.Unmarshal(payload.Error, &nested); err == nil {
			if msg := strings.TrimSpace(nested.Message); msg != "" {
				return msg
			}
		}
		if msg := strings.TrimSpace(common.JsonRawMessageToString(payload.Error)); msg != "" {
			return msg
		}
	}
	return "upstream image stream returned error event"
}

func openaiImageJSONAsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	// Only decode usage/error. Do not Unmarshal data[] into dto.ImageResponse —
	// b64_json values are large and would be copied into Go strings then
	// re-marshaled for each SSE event.
	var usageResp dto.SimpleResponse
	if err := common.Unmarshal(responseBody, &usageResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := usageResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)

	info.UpdateImageCount(openaiImageResponseCount(responseBody))

	helper.SetEventStreamHeaders(c)
	c.Status(http.StatusOK)

	created := ojson.GetBytes(responseBody, "created").Int()
	if created == 0 {
		created = time.Now().Unix()
	}
	if info != nil {
		info.SetFirstResponseTime()
	}

	validUsage := service.ValidUsage(&usageResp.Usage)
	var usageJSON []byte
	if validUsage {
		usageJSON, err = common.Marshal(usageResp.Usage)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	// ojson.Result.Array returns the element list for an array and a single
	// element for an object-shaped data. The results share memory with
	// responseBody, which stays unchanged here, so the fields are forwarded
	// without copying. Entries without url or b64_json carry no image and are
	// not forwarded.
	emitted := 0
	for _, image := range ojson.GetBytesNoCopy(responseBody, "data").Array() {
		if !openaiImageDataHasField(image, "url") && !openaiImageDataHasField(image, "b64_json") {
			continue
		}
		payload := ojson.NewDocString(`{"type":"image_generation.completed"}`)
		if err := payload.Set("created_at", created); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if validUsage {
			if err := payload.SetRawBytes("usage", usageJSON); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		// The event keeps its field order with b64_json last. The Doc writes
		// the event once, so the large blob is copied only into the output.
		for _, field := range []string{"url", "revised_prompt", "b64_json"} {
			value := image.Get(field)
			if value.Type != ojson.String || value.Raw == `""` {
				continue
			}
			if err := payload.SetRaw(field, value.Raw); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		if writeErr := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "image_generation.completed"}, payload.String()); writeErr != nil {
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			}
			return &usageResp.Usage, nil
		}
		emitted++
	}
	if err := writeOpenaiImageStreamDone(c); err != nil {
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
		}
		return &usageResp.Usage, nil
	}
	if info != nil {
		info.ReceivedResponseCount += emitted
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	}
	return &usageResp.Usage, nil
}

func writeOpenaiImageStreamDone(c *gin.Context) error {
	return helper.StringData(c, "[DONE]")
}
