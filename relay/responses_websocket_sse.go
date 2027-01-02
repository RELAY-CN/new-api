package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/requestpatch"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// 无状态 HTTP 上游没有 WS 连接内的续接缓存。只在本连接保留最近一轮，随连接释放。
type responsesSSEBridge struct {
	id     string
	input  common.RawMessage
	output common.RawMessage
}

// 只在明确拒绝升级、尚未发出 create 时重用同一渠道。鉴权、限流和网络错误沿用原策略。
func responsesUpgradeUnsupported(err error) bool {
	var rejection *types.NewAPIError
	if !errors.Is(err, websocket.ErrBadHandshake) || !errors.As(err, &rejection) {
		return false
	}
	switch rejection.StatusCode {
	case http.StatusOK, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUpgradeRequired, http.StatusNotImplemented:
		return true
	}
	return false
}

func (event responsesWSErrorEvent) routeUnavailable(channelType int) bool {
	if channelType != constant.ChannelTypeNewAPI && channelType != constant.ChannelTypeSub2API {
		return false
	}
	switch event.Status {
	case http.StatusNotFound, http.StatusServiceUnavailable:
		return event.Error.Code == string(types.ErrorCodeModelNotFound)
	case http.StatusBadRequest:
		return event.Error.Code == string(appdto.FilterResponsesWebSocket)
	}
	return false
}

func (b *responsesSSEBridge) resume(create *responsesWSCreateRequest) error {
	req := &create.Request
	if b.id == "" || req.PreviousResponseID != b.id {
		return nil
	}
	items := make([]common.RawMessage, 0)
	for _, part := range []common.RawMessage{b.input, b.output, req.Input} {
		part = bytes.TrimSpace(part)
		if len(part) == 0 || bytes.Equal(part, []byte("null")) {
			continue
		}
		if part[0] == '"' {
			message, err := common.Marshal(gin.H{"role": "user", "content": part})
			if err != nil {
				return err
			}
			items = append(items, message)
			continue
		}
		var list []common.RawMessage
		if err := common.Unmarshal(part, &list); err != nil {
			return err
		}
		items = append(items, list...)
	}
	input, err := common.Marshal(items)
	if err != nil {
		return err
	}
	doc := ojson.NewDoc(create.Body)
	if err := relaycommon.DeleteJSONMember(doc, "previous_response_id"); err != nil {
		return err
	}
	if err := doc.SetRawBytes("input", input); err != nil {
		return err
	}
	create.Body = doc.Bytes()
	if requestplugin.OverBodyLimit(create.Body) {
		return common.ErrRequestBodyTooLarge
	}
	create.resumedFrom = b.id
	req.Input, req.PreviousResponseID = input, ""
	return nil
}

func (b *responsesSSEBridge) remember(req *dto.OpenAIResponsesRequest, response *dto.OpenAIResponsesResponse, body []byte, buffered *relayconvert.ResponsesBufferedAccumulator, hasOutput bool) error {
	*b = responsesSSEBridge{}
	if response.ID == "" || string(req.Store) == "true" {
		return nil
	}
	// 优先保留上游原始字段，只有缺少末帧 output 时才从增量恢复。
	output := common.RawMessage(ojson.GetBytes(body, "response.output").Raw)
	if len(response.Output) == 0 && buffered != nil {
		buffered.SupplementResponseOutput(response)
		var err error
		output, err = common.Marshal(response.Output)
		if err != nil {
			return err
		}
	}
	if len(response.Output) == 0 && hasOutput || int64(len(req.Input)+len(output)) > requestpatch.MaxBodyBytes() {
		return nil
	}
	*b = responsesSSEBridge{id: response.ID, input: req.Input, output: output}
	return nil
}

// generate:false 是 Codex 的预热请求，不能向 HTTP 上游提交一次实际生成。
func (s *responsesWSSession) warmupSSE(state *responsesWSCallState, create responsesWSCreateRequest) *types.NewAPIError {
	id := "resp_" + common.GetUUID()
	response := gin.H{"id": id, "object": "response", "model": create.Request.Model, "created_at": time.Now().Unix(), "status": "in_progress", "output": []any{}}
	if err := s.writeClient(websocket.TextMessage, create.lifecycleEvent("response.created", response)); err != nil {
		return types.NewError(err, types.ErrorCodeBadResponse)
	}
	response["status"] = "completed"
	response["usage"] = gin.H{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}
	state.terminal = &responsesWSMessage{kind: websocket.TextMessage, body: create.lifecycleEvent("response.completed", response)}
	s.lockedModel = create.Request.Model
	*s.sse = responsesSSEBridge{id: id, input: create.Request.Input}
	return nil
}

func (create *responsesWSCreateRequest) lifecycleEvent(kind string, response gin.H) []byte {
	event := gin.H{"type": kind, "response": response}
	if create.StreamID != "" {
		event["stream_id"] = create.StreamID
	}
	body, _ := common.Marshal(event)
	return body
}

func (create *responsesWSCreateRequest) prepareHTTPStream(c *gin.Context, info *relaycommon.RelayInfo) error {
	// HTTP 适配器负责请求转换、流解析和唯一一次结算。下游连接由 WS 控制帧保活。
	info.ClientWs, info.DisablePing = nil, true
	create.Request.Stream = common.GetPointer(true)
	info.Request = &create.Request
	c.Request.Header.Del("OpenAI-Beta")
	c.Request.Header.Set("Accept", "text/event-stream")
	delete(info.RequestHeaders, http.CanonicalHeaderKey("OpenAI-Beta"))
	if info.RequestHeaders != nil {
		info.RequestHeaders["Accept"] = "text/event-stream"
	}
	doc := ojson.NewDoc(create.Body)
	for _, key := range []string{"type", "event_id", "background", "stream_options", "stream_id", "generate"} {
		if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
			return err
		}
	}
	if err := doc.Set("stream", true); err != nil {
		return err
	}
	if requestplugin.OverBodyLimit(doc.Bytes()) {
		return common.ErrRequestBodyTooLarge
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(bytes.NewReader(doc.Bytes()))
	c.Request.ContentLength = int64(len(doc.Bytes()))
	return nil
}

func (s *responsesWSSession) runSSE(c *gin.Context, state *responsesWSCallState, info *relaycommon.RelayInfo, create responsesWSCreateRequest, channel *model.Channel) *types.NewAPIError {
	if string(create.Generate) == "false" {
		// 升级被拒前已按原生 WS 路径预扣，预热没有实际生成。
		if info.Billing != nil {
			info.Billing.Refund(c)
		}
		return s.warmupSSE(state, create)
	}
	if err := create.prepareHTTPStream(c, info); err != nil {
		return newResponsesWSInvalidRequestError(err)
	}

	// 上游还没返回响应头时也能取消。只结束本次 POST，保留下游连接给下一轮。
	request := c.Request
	ctx, cancel := context.WithCancelCause(request.Context())
	c.Request = request.WithContext(ctx)
	var responseID atomic.Value
	cancelled := errors.New("response cancelled")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case control := <-state.controls:
				id := ojson.GetBytes(control.body, "response_id").Str
				if (control.streamID != "" && control.streamID != create.StreamID) || (id != "" && id != responseID.Load()) {
					s.sendError(control.eventID, control.streamID, newResponsesWSInvalidRequestError(errors.New("response not active")))
					continue
				}
				cancel(cancelled)
				return
			}
		}
	}()
	defer func() {
		cancel(nil)
		<-done
		c.Request = request
	}()

	var socket *requestplugin.SocketResponse
	var buffered *relayconvert.ResponsesBufferedAccumulator
	remaining := requestpatch.MaxBodyBytes() - int64(len(create.Request.Input))
	started := false
	c.Set(helper.ResponsesEventSinkKey, func(event dto.ResponsesStreamResponse, data string) error {
		if !started {
			started = true
			if s.lockedChannelID == 0 {
				s.lockChannel(c, channel, info)
			}
			if event.Type != "error" && event.Type != "response.error" {
				service.RecordChannelAffinity(c, channel.Id)
			}
			socket = requestplugin.ResponsesSocket(c, info, func(body []byte) {
				if err := s.writeClient(websocket.TextMessage, body); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
			})
			// 仅补齐无状态上游省略的末帧 output，回复插件过滤前的内容不能进入续接历史。
			if socket == nil && string(create.Request.Store) != "true" {
				buffered = relayconvert.NewResponsesBufferedAccumulator()
			}
		}
		body := []byte(data)
		if event.Response != nil && event.Response.ID != "" {
			responseID.Store(event.Response.ID)
		}
		var err error
		if create.StreamID != "" {
			body, err = ojson.SetBytes(body, "stream_id", create.StreamID)
			if err != nil {
				return err
			}
		}
		if create.resumedFrom != "" && event.Response != nil {
			body, err = ojson.SetBytes(body, "response.previous_response_id", create.resumedFrom)
			if err != nil {
				return err
			}
		}
		if event.IsTerminal() || event.Type == "error" || event.Type == "response.error" {
			if socket != nil {
				body = socket.Terminal(body)
				if stop := socket.Stopped(); stop != nil {
					return stop
				}
			}
			if event.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
				if err := s.sse.remember(&create.Request, event.Response, body, buffered, info.Generation.HasOutput); err != nil {
					return err
				}
			}
			state.terminal = &responsesWSMessage{kind: websocket.TextMessage, body: body}
			return nil
		}
		if socket != nil {
			socket.Event(body)
			if stop := socket.Stopped(); stop != nil {
				return stop
			}
			return nil
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			buffered = nil
		}
		if buffered != nil {
			buffered.ProcessEvent(&event)
		}
		if err := s.writeClient(websocket.TextMessage, body); err != nil {
			s.shutdown(websocket.CloseInternalServerErr, "")
			return err
		}
		return nil
	})
	apiErr := ResponsesHelper(c, info)
	if state.terminal != nil {
		return nil
	}
	if socket != nil {
		socket.Finish()
		if stop := socket.Stopped(); stop != nil {
			return stop
		}
	}
	if context.Cause(ctx) == cancelled {
		if apiErr != nil && info.Billing != nil {
			info.Billing.Refund(c)
		}
		id, _ := responseID.Load().(string)
		body := create.lifecycleEvent(dto.ResponsesEventCancelled, gin.H{"id": id, "object": "response", "status": "cancelled", "output": []any{}})
		state.terminal = &responsesWSMessage{kind: websocket.TextMessage, body: body}
		return nil
	}
	if apiErr != nil {
		recordResponsesWSPluginError(c, info, apiErr)
		return apiErr
	}
	return types.NewErrorWithStatusCode(errors.New("upstream stream ended before a terminal event"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}
