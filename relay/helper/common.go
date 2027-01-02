package helper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// streamKeepAliveWriter 在业务写入前保活，写入开始时等待心跳退出。
type streamKeepAliveWriter struct {
	gin.ResponseWriter
	mutex       sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
	lastPing    time.Time
	pingContext *gin.Context
}

func (writer *streamKeepAliveWriter) stop() {
	writer.cancel()
	<-writer.done
}

func (writer *streamKeepAliveWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *streamKeepAliveWriter) Write(data []byte) (int, error) {
	writer.stop()
	return writer.ResponseWriter.Write(data)
}

func (writer *streamKeepAliveWriter) WriteString(data string) (int, error) {
	writer.stop()
	return writer.ResponseWriter.WriteString(data)
}

func (writer *streamKeepAliveWriter) WriteHeader(status int) {
	writer.stop()
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *streamKeepAliveWriter) WriteHeaderNow() {
	writer.stop()
	writer.ResponseWriter.WriteHeaderNow()
}

func (writer *streamKeepAliveWriter) Flush() {
	writer.stop()
	writer.ResponseWriter.Flush()
}

func (writer *streamKeepAliveWriter) Status() int {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Status()
}

func (writer *streamKeepAliveWriter) Size() int {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Size()
}

func (writer *streamKeepAliveWriter) Written() bool {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Written()
}

func (writer *streamKeepAliveWriter) ping() error {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return PingData(writer.pingContext)
}

// StartStreamKeepAlive 按 interval 发送心跳，覆盖请求准备和重试；业务写入开始后交给流处理器。
// 内层请求复用外层的保活，内层清理不会提前结束它。
func StartStreamKeepAlive(c *gin.Context, interval time.Duration) func() {
	if previous := keepAliveWriter(c); previous != nil {
		select {
		case <-previous.done:
			if c.Writer == gin.ResponseWriter(previous) {
				c.Writer = previous.ResponseWriter
			}
		default:
			return func() {}
		}
	}
	if requestContextDone(c) {
		return func() {}
	}
	if interval <= 0 {
		interval = DefaultPingInterval
	}
	SetEventStreamHeaders(c)
	ctx, cancel := context.WithCancel(c.Request.Context())
	pingContext := c.Copy()
	// 心跳使用原 writer，业务写入才会触发交接。
	pingContext.Writer = c.Writer
	writer := &streamKeepAliveWriter{ResponseWriter: c.Writer, cancel: cancel, done: make(chan struct{}), pingContext: pingContext}
	c.Writer = writer
	go writer.keepAlive(ctx, interval)
	return writer.stop
}

// keepAliveWriter 返回 c.Writer 链上的请求保活，包括被其他 writer（如请求插件的回复检查）包裹的情况。
func keepAliveWriter(c *gin.Context) *streamKeepAliveWriter {
	var writer http.ResponseWriter = c.Writer
	for writer != nil {
		if keepAlive, ok := writer.(*streamKeepAliveWriter); ok {
			return keepAlive
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		writer = unwrapper.Unwrap()
	}
	return nil
}

func (writer *streamKeepAliveWriter) keepAlive(ctx context.Context, interval time.Duration) {
	defer close(writer.done)
	defer writer.cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.LogDebug(writer.pingContext, "SSE ping goroutine panic recovered: %v", recovered)
		}
	}()
	writer.lastPing = time.Now()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case tick := <-ticker.C:
			if ctx.Err() != nil || writer.ping() != nil {
				return
			}
			writer.lastPing = tick
		}
	}
}

func FlushWriter(c *gin.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("flush panic recovered: %v", r)
		}
	}()

	if c == nil || c.Writer == nil {
		return nil
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return errors.New("streaming error: flusher not found")
	}

	flusher.Flush()
	// Gin's http.Flusher wrapper discards the underlying FlushError result.
	// Flush wrappers first so their buffers are preserved, then surface any
	// stored write error from an error-aware writer underneath them.
	var writer http.ResponseWriter = c.Writer
	for {
		if flusher, ok := writer.(interface{ FlushError() error }); ok {
			return flusher.FlushError()
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		writer = unwrapper.Unwrap()
	}
	return nil
}

func requestContextDone(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

const streamWriterKey = "event_stream_headers_set"

func SetEventStreamHeaders(c *gin.Context) {
	if _, exists := c.Get(streamWriterKey); exists {
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache, no-transform")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("Transfer-Encoding", "chunked")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer = &streamResponseWriter{ResponseWriter: c.Writer}
	c.Set(streamWriterKey, c.Writer)
}

func ClaudeData(c *gin.Context, resp dto.ClaudeResponse) error {
	if requestContextDone(c) {
		return nil
	}

	jsonData, err := common.Marshal(resp)
	if err != nil {
		common.SysError(common.LogText("error marshalling stream response: %s", err.Error()))
	} else {
		c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("event: %s\n", resp.Type)})
		c.Render(-1, common.CustomEvent{Data: "data: " + string(jsonData)})
	}
	_ = FlushWriter(c)
	return nil
}

func ClaudeChunkData(c *gin.Context, resp dto.ClaudeResponse, data string) error {
	if raw := common.StringToByteSlice(data); service.IsErrorEvent(resp.Type, raw) {
		data = string(service.UpstreamErrorEvent(raw, common.UpstreamAddresses(c)...))
	}
	return writeStreamEvent(c, resp.Type, data)
}

// ResponsesEventSinkKey 让 WebSocket 桥在 SSE 编码前接收适配器处理过的事件。
const ResponsesEventSinkKey = "responses_event_sink"

func ResponseChunkData(c *gin.Context, resp dto.ResponsesStreamResponse, data string) error {
	if sink, ok := c.Get(ResponsesEventSinkKey); ok {
		return sink.(func(dto.ResponsesStreamResponse, string) error)(resp, data)
	}
	return writeStreamEvent(c, resp.Type, data)
}

// AgentResponseOutput 跟踪一次 Responses 生成中是否只有推理，不能用计费输出代替可交付结果。
type AgentResponseOutput struct {
	sawReasoning     bool
	hasResultOrUsage bool
}

func (s *AgentResponseOutput) observe(event *dto.ResponsesStreamResponse) {
	if s.hasResultOrUsage {
		return
	}
	if response := event.Response; response != nil {
		usage := response.Usage
		if dto.HasOpenAIUsageTokens(usage) || service.UsageHasOutputTokens(usage) || usage != nil && usage.BillingUsage != nil {
			s.hasResultOrUsage = true
			return
		}
		for i := range response.Output {
			if response.Output[i].Type != "reasoning" {
				s.hasResultOrUsage = true
				return
			}
			s.sawReasoning = true
		}
	}
	switch event.Type {
	case "response.created", "response.in_progress", "response.queued", "response.completed", "response.done":
		return
	case dto.ResponsesOutputTypeItemAdded, dto.ResponsesOutputTypeItemDone:
		if event.Item != nil && event.Item.Type == "reasoning" {
			s.sawReasoning = true
		} else {
			s.hasResultOrUsage = true
		}
	default:
		// 其他输出（包括拒答、工具调用及扩展事件）可能只出现在中间帧。
		if strings.HasPrefix(event.Type, "response.reasoning") {
			s.sawReasoning = true
		} else if strings.HasPrefix(event.Type, "response.") {
			s.hasResultOrUsage = true
		}
	}
}

// CheckCompletion 在原始事件计量后调用。仅需替换终帧时返回新数据。
func (s *AgentResponseOutput) CheckCompletion(c *gin.Context, info *relaycommon.RelayInfo, accumulator *service.ResponsesUsageAccumulator, event *dto.ResponsesStreamResponse, raw []byte) ([]byte, error) {
	s.observe(event)
	if s.hasResultOrUsage || !s.sawReasoning || (event.Type != "response.completed" && event.Type != "response.done") {
		return nil, nil
	}
	if event.Response == nil || event.Response.Error != nil || event.Response.IncompleteDetails != nil ||
		info.StreamStatus.ResponseOutcome() != string(relaycommon.ResponseOutcomeCompleted) || !isAgentStream(c, info) {
		return nil, nil
	}

	// 客户端收到 completed 就结束本轮。沿用原响应、序号和流标识，只替换终态。
	detail := gin.H{
		"type":    "server_error",
		"code":    types.ErrorCodeEmptyResponse,
		"status":  http.StatusBadGateway,
		"message": types.ErrorMessage(i18n.T(c, i18n.MsgRelayUpstreamNoOutput), true),
	}
	doc := ojson.NewDoc(raw)
	if err := relaycommon.SetJSONMember(doc, "", "type", "response.failed"); err != nil {
		return nil, err
	}
	if err := relaycommon.SetJSONMember(doc, "response", "status", "failed"); err != nil {
		return nil, err
	}
	if err := relaycommon.SetJSONMember(doc, "response", "error", detail); err != nil {
		return nil, err
	}
	// 客户端错误不能当作上游显式拒绝，否则会漏掉已处理的输入用量。
	accumulator.Finish()
	info.StreamStatus.MarkFailed(string(types.ErrorCodeEmptyResponse), "server_error", http.StatusBadGateway)
	event.Type = "response.failed"
	return doc.Bytes(), nil
}

func writeStreamEvent(c *gin.Context, eventType, data string) error {
	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	event := common.CustomEvent{Data: fmt.Sprintf("event: %s\n", eventType)}
	if err := event.Render(c.Writer); err != nil {
		return err
	}
	event.Data = fmt.Sprintf("data: %s", data)
	if err := event.Render(c.Writer); err != nil {
		return err
	}
	return FlushWriter(c)
}

func StringData(c *gin.Context, str string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	c.Render(-1, common.CustomEvent{Data: "data: " + str})
	return FlushWriter(c)
}

func isAgentStreamClient(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	ua := strings.ToLower(c.Request.UserAgent())
	return ua == "magpie" || strings.HasPrefix(ua, "magpie/") || strings.HasPrefix(ua, "codex") ||
		strings.HasPrefix(ua, "claude-cli/") || strings.HasPrefix(ua, "claude-code/") ||
		strings.HasPrefix(strings.ToLower(c.GetHeader("Originator")), "codex") || isGoogleGeminiSDKClient(c)
}

func isGoogleGeminiSDKClient(c *gin.Context) bool {
	return c != nil && c.Request != nil && strings.HasPrefix(strings.ToLower(c.Request.UserAgent()), "google-genai-sdk/")
}

func streamPing(c *gin.Context) string {
	if isAgentStreamClient(c) && (c.Request.URL.Path == "/v1/responses" || c.Request.URL.Path == "/v1/messages") {
		// Codex 只按带 data 的事件刷新空闲计时。ping 不占用上游的响应 ID 和序号。
		return "event: ping\ndata: {\"type\":\"ping\"}\n\n"
	}
	return ": PING\n\n"
}

func PingData(c *gin.Context) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	// 请求准备、流扫描和各次重试共用同一份心跳计数，业务帧永远不计入。
	value, _ := c.Get(streamWriterKey)
	stream, _ := value.(*streamResponseWriter)
	if stream != nil {
		stream.pingMu.Lock()
		defer stream.pingMu.Unlock()
	}
	n, err := c.Writer.Write([]byte(streamPing(c)))
	if err != nil {
		return fmt.Errorf("write ping data failed: %w", err)
	}
	if err := FlushWriter(c); err != nil {
		return err
	}
	if stream != nil {
		stream.pingBytes += n
	}
	return nil
}

func ObjectData(c *gin.Context, object any) error {
	if object == nil {
		return errors.New("object is nil")
	}
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	return StringData(c, string(jsonData))
}

func Done(c *gin.Context) {
	_ = StringData(c, "[DONE]")
}

// StreamErrorData ends a stream whose response has already started with an
// error event in the client's protocol, and records the failure on the
// response stream status.
func StreamErrorData(c *gin.Context, format types.RelayFormat, apiError *types.NewAPIError) {
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	if status == nil {
		status = relaycommon.NewStreamStatus()
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	}
	// 适配器在终帧送达后仍可能为退款返回错误，下游只能收到一个终帧。
	if format == types.RelayFormatOpenAIResponses && status.ResponseOutcome() != "" {
		return
	}
	status.MarkFailed(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
	StreamErrorEvent(c, format, apiError)
	if format != types.RelayFormatClaude && format != types.RelayFormatGemini && format != types.RelayFormatOpenAIResponses {
		Done(c)
	}
}

// StreamErrorEvent writes only the error frame. The caller owns stream termination.
func StreamErrorEvent(c *gin.Context, format types.RelayFormat, apiError *types.NewAPIError) {
	upstreamURLs := common.UpstreamAddresses(c)
	// 心跳已提交 HTTP 200，流内错误仍要保留上游状态，供下游区分权限拒绝和临时故障。
	if format == types.RelayFormatClaude {
		clientErr := apiError.ClientClaudeError(upstreamURLs...)
		_ = ClaudeData(c, dto.ClaudeResponse{Type: "error", Error: gin.H{
			"type": clientErr.Type, "message": clientErr.Message, "status": apiError.StatusCode,
		}})
		return
	}
	clientErr := apiError.ClientOpenAIError(upstreamURLs...)
	code := clientErr.Type
	if clientErr.Code != nil && clientErr.Code != "" {
		code = fmt.Sprint(clientErr.Code)
	}
	if format == types.RelayFormatOpenAIResponses {
		// 下游按 type 识别请求错误，param 只使用对外过滤后的字段路径。
		detail := gin.H{
			"code":    code,
			"message": clientErr.Message,
			"type":    clientErr.Type,
			"status":  apiError.StatusCode,
		}
		if clientErr.Param != "" {
			detail["param"] = clientErr.Param
		}
		data, err := common.Marshal(gin.H{
			"type":            "response.failed",
			"sequence_number": 0,
			"response": gin.H{
				"id":         "resp_" + c.GetString(common.RequestIdKey),
				"object":     "response",
				"created_at": time.Now().Unix(),
				"model":      common.GetContextKeyString(c, constant.ContextKeyOriginalModel),
				"status":     "failed",
				"output":     []any{},
				"error":      detail,
			},
		})
		if err == nil {
			err = writeStreamEvent(c, "response.failed", string(data))
		}
		if err != nil {
			status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
			status.RecordError(err.Error())
		}
		return
	}
	if format == types.RelayFormatGemini {
		_ = ObjectData(c, gin.H{"error": gin.H{
			"code":    apiError.StatusCode,
			"message": clientErr.Message,
			"status":  geminiRPCStatus(apiError.StatusCode),
		}})
		return
	}
	_ = ObjectData(c, gin.H{"error": clientErr})
}

// Gemini 的流内错误仍使用 Google RPC 状态名，HTTP 状态码保留在 code 字段。
func geminiRPCStatus(code int) string {
	switch code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout, 524: // Cloudflare 等待源站响应超时。
		return "DEADLINE_EXCEEDED"
	case http.StatusConflict:
		return "ABORTED"
	case 499:
		return "CANCELLED"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusInternalServerError:
		return "INTERNAL"
	case http.StatusNotImplemented:
		return "UNIMPLEMENTED"
	case http.StatusBadGateway, http.StatusServiceUnavailable, 529:
		return "UNAVAILABLE"
	default:
		return "UNKNOWN"
	}
}

func WssString(c *gin.Context, ws *websocket.Conn, str string) error {
	if ws == nil {
		logger.LogError(c, common.LogText("websocket connection is nil"))
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", str))
	return ws.WriteMessage(1, []byte(str))
}

func WssObject(c *gin.Context, ws *websocket.Conn, object any) error {
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	if ws == nil {
		logger.LogError(c, common.LogText("websocket connection is nil"))
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", jsonData))
	return ws.WriteMessage(1, jsonData)
}

func WssError(c *gin.Context, ws *websocket.Conn, openaiError types.OpenAIError) {
	if ws == nil {
		return
	}
	errorObj := &dto.RealtimeEvent{
		Type:    "error",
		EventId: GetLocalRealtimeID(c),
		Error:   &openaiError,
	}
	_ = WssObject(c, ws, errorObj)
}

func GetResponseID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("chatcmpl-%s", logID)
}

func GetLocalRealtimeID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("evt_%s", logID)
}

func GenerateStartEmptyResponse(id string, createAt int64, model string, systemFingerprint *string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: systemFingerprint,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: common.GetPointer(""),
				},
			},
		},
	}
}

func GenerateStopResponse(id string, createAt int64, model string, finishReason string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				FinishReason: &finishReason,
			},
		},
	}
}

func GenerateFinalUsageResponse(id string, createAt int64, model string, usage dto.Usage) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices:           make([]dto.ChatCompletionsStreamResponseChoice, 0),
		Usage:             &usage,
	}
}
