package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/MoeForge/moego/ojson"
	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
)

const (
	InitialScannerBufferSize    = 2 << 10 // 常规增量事件很短，长行由 Scanner 按需扩容。
	DefaultMaxScannerBufferSize = 128 << 20
	DefaultPingInterval         = 10 * time.Second
	// streamWriteTimeout bounds a write blocked on a client that stopped
	// reading so the unconditional wg.Wait() in cleanup can always finish.
	// Without it, a connected client with a full TCP buffer (no server
	// WriteTimeout) could hang the handler forever. StreamWriteBudget adds the
	// time a client reading at streamMinClientRate needs for the data.
	streamWriteTimeout  = 30 * time.Second
	streamMinClientRate = 8 << 10 // bytes per second
	// maxNonEventText bounds what is kept of upstream text sent outside SSE
	// events in a stream that carries none.
	maxNonEventText = 2 << 10
)

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

// NewStreamScanner shares relay scanner configuration. Callers buffering bounded
// task state may additionally cap a line without increasing the configured limit.
func NewStreamScanner(reader io.Reader, maxBytes ...int) *bufio.Scanner {
	limit := getScannerBufferSize()
	if len(maxBytes) > 0 && maxBytes[0] > 0 {
		limit = min(limit, maxBytes[0])
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, min(InitialScannerBufferSize, limit)), limit)
	return scanner
}

// TrackGenerationStream supplies terminal tracking for adaptors that own
// their scanner (e.g. NDJSON). They mark protocol success/failure themselves.
// Do not synthesize SSE no-event errors here: these transports keep their
// original response and retry behavior even when the upstream ends early.
func TrackGenerationStream(c *gin.Context, info *relaycommon.RelayInfo, scanner *bufio.Scanner) func() {
	status := relaycommon.NewStreamStatus()
	status.RequireTerminal()
	info.StreamStatus = status
	return func() {
		if info.Generation.DownstreamStopped || c.Request != nil && c.Request.Context().Err() != nil {
			status.SetEndReason(relaycommon.StreamEndReasonClientGone, nil)
		} else if err := scanner.Err(); err != nil {
			status.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
		} else {
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
		}
	}
}

func copyCodexSSEHeaders(c *gin.Context, resp *http.Response) {
	if c == nil || c.Writer == nil || resp == nil {
		return
	}
	// codex
	for _, name := range []string{"X-Reasoning-Included", "X-Codex-Turn-State"} {
		values := resp.Header.Values(name)
		if !service.ShouldCopyUpstreamHeader(c, name, values) {
			continue
		}
		for _, value := range values {
			if value != "" {
				c.Writer.Header().Add(name, value)
			}
		}
	}
}

// StreamWriteBudget gives the writes of one stream a deadline of
// streamWriteTimeout past the time a client reading at streamMinClientRate
// needs for everything written so far. A fixed deadline per write cut slow
// clients off in the middle of a multi-megabyte image event, and the timeout
// looked like a client disconnect. The budget carries over between writes
// because the kernel can still hold megabytes of earlier writes and wakes a
// blocked writer only after a large part of them drains. A client that stops
// reading is still cut off once the budget runs out. Callers serialize writes.
type StreamWriteBudget struct {
	drainBy time.Time
}

// Deadline returns the write deadline for n more bytes written at now.
func (b *StreamWriteBudget) Deadline(now time.Time, n int) time.Time {
	if b.drainBy.Before(now) {
		b.drainBy = now
	}
	b.drainBy = b.drainBy.Add(time.Duration(n) * time.Second / streamMinClientRate)
	return b.drainBy.Add(streamWriteTimeout)
}

// streamResponseWriter sets the connection write deadline from its budget
// before every write. Writers that don't support deadlines (e.g. httptest
// recorders) are silently ignored.
type streamResponseWriter struct {
	gin.ResponseWriter
	budget    StreamWriteBudget
	pingMu    sync.Mutex
	pingBytes int
}

// OnlyKeepAliveWritten 只有成功刷出的心跳才能跨重试保留。
func (w *streamResponseWriter) OnlyKeepAliveWritten() bool {
	w.pingMu.Lock()
	defer w.pingMu.Unlock()
	return w.pingBytes > 0 && w.ResponseWriter.Size() == w.pingBytes
}

func (w *streamResponseWriter) Write(p []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.budget.Deadline(time.Now(), len(p)))
	return w.ResponseWriter.Write(p)
}

func (w *streamResponseWriter) WriteString(s string) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.budget.Deadline(time.Now(), len(s)))
	return w.ResponseWriter.WriteString(s)
}

// Unwrap lets http.ResponseController reach the connection.
func (w *streamResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// StreamScannerOption customizes StreamScannerHandler behavior.
type StreamScannerOption func(*streamScannerConfig)

type streamScannerConfig struct {
	isFirstResponse func(data string) bool
}

// WithFirstResponsePredicate delays info.SetFirstResponseTime until a
// non-[DONE] SSE data frame satisfies pred. A nil predicate preserves the
// default behavior of recording the first non-[DONE] data frame.
func WithFirstResponsePredicate(pred func(data string) bool) StreamScannerOption {
	return func(cfg *streamScannerConfig) {
		cfg.isFirstResponse = pred
	}
}

func isTextStream(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if !info.IsStream || c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	return (info.RelayFormat == types.RelayFormatOpenAIResponses && c.Request.URL.Path == "/v1/responses") ||
		(info.RelayFormat == types.RelayFormatClaude && c.Request.URL.Path == "/v1/messages") ||
		(info.RelayFormat == types.RelayFormatOpenAI && c.Request.URL.Path == "/v1/chat/completions")
}

func isAgentStream(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if !info.IsStream || !isAgentStreamClient(c) {
		return false
	}
	return isTextStream(c, info) || (info.RelayFormat == types.RelayFormatGemini &&
		((info.ChannelMeta != nil && info.OpenAICompatibility) || isGoogleGeminiSDKClient(c)))
}

// StreamIdleTimeout 只计算上游静默时间，下游心跳不能延长等待。
func StreamIdleTimeout(c *gin.Context, info *relaycommon.RelayInfo) time.Duration {
	seconds := constant.StreamingTimeout
	if seconds <= 0 {
		seconds = constant.DefaultStreamingTimeout
	}
	// 对齐 Magpie 长思考等待窗口。显式配置的超时即使与普通默认值相同也优先。
	if seconds == constant.DefaultStreamingTimeout && os.Getenv("STREAMING_TIMEOUT") == "" && isAgentStream(c, info) {
		return 30 * time.Minute
	}
	return time.Duration(seconds) * time.Second
}

// StreamPingInterval 统一等待响应头和读取流时的保活间隔，零表示关闭。
func StreamPingInterval(c *gin.Context, info *relaycommon.RelayInfo) time.Duration {
	if info.DisablePing || info.ClientWs != nil || (info.RelayFormat == types.RelayFormatGemini && isGoogleGeminiSDKClient(c)) {
		return 0
	}
	settings := operation_setting.GetGeneralSetting()
	var interval time.Duration
	if settings.PingIntervalEnabled {
		interval = time.Duration(settings.PingIntervalSeconds) * time.Second
		if interval <= 0 {
			interval = DefaultPingInterval
		}
	}
	if interval > 0 && interval <= DefaultPingInterval {
		return interval
	}
	// Cloudflare 转发时可能丢失客户端标识，CF-Ray 只触发下游保活，不延长上游等待。
	if isAgentStream(c, info) || (isTextStream(c, info) && c.GetHeader("CF-Ray") != "") {
		return DefaultPingInterval
	}
	return interval
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult), opts ...StreamScannerOption) {

	if resp == nil || dataHandler == nil {
		return
	}

	var cfg streamScannerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	// Finish the request keepalive before changing headers. The scanner owns
	// subsequent ping and data writes through its shared write mutex.
	var lastPing time.Time
	if writer := keepAliveWriter(c); writer != nil {
		writer.stop()
		lastPing = writer.lastPing
	}

	// 无条件新建 StreamStatus
	info.StreamStatus = relaycommon.NewStreamStatus()
	// Text the upstream sends outside SSE events before its first event, such
	// as a JSON error body returned with status 200, explains a stream that
	// never produces one. Only the scanner goroutine writes it, and it is read
	// after that goroutine has exited.
	receivedBefore := info.ReceivedResponseCount
	var nonEventText strings.Builder

	ctx, cancel := context.WithCancel(context.Background())

	streamingTimeout := StreamIdleTimeout(c, info)

	var (
		stopChan    = make(chan bool, 3) // 增加缓冲区避免阻塞
		scanner     = NewStreamScanner(resp.Body)
		ticker      = time.NewTicker(streamingTimeout)
		pingTimer   *time.Timer
		writeMutex  sync.Mutex     // Mutex to protect concurrent writes
		wg          sync.WaitGroup // 用于等待所有 goroutine 退出
		cleanupOnce sync.Once
		stopOnce    sync.Once
	)

	stop := func() {
		stopOnce.Do(func() {
			close(stopChan)
		})
	}

	pingInterval := StreamPingInterval(c, info)
	if pingInterval > 0 {
		// 响应头到达时沿用原来的心跳期限，重新计时会让静默期接近两个间隔。
		delay := pingInterval
		if !lastPing.IsZero() {
			delay -= time.Since(lastPing)
		}
		pingTimer = time.NewTimer(delay)
	}

	logger.LogDebug(c, "relay timeout seconds: %d", common.RelayTimeout)
	logger.LogDebug(c, "relay max idle conns: %d", common.RelayMaxIdleConns)
	logger.LogDebug(c, "relay max idle conns per host: %d", common.RelayMaxIdleConnsPerHost)
	logger.LogDebug(c, "streaming timeout seconds: %d", int64(streamingTimeout.Seconds()))
	logger.LogDebug(c, "ping interval seconds: %d", int64(pingInterval.Seconds()))

	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			stop()
			if resp.Body != nil {
				_ = resp.Body.Close()
			}

			ticker.Stop()
			wg.Wait()
			if pingTimer != nil {
				pingTimer.Stop()
			}
		})
	}
	// Ensure gin.Context is not returned to Gin's pool while any stream goroutine can still use it.
	defer cleanup()

	scanner.Split(bufio.ScanLines)
	copyCodexSSEHeaders(c, resp)
	SetEventStreamHeaders(c)

	ctx = context.WithValue(ctx, "stop_chan", stopChan)

	// Handle ping data sending with improved error handling
	if pingTimer != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogError(c, common.LogText("ping goroutine panic: %v", r))
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("ping panic: %v", r))
					stop()
				}
				logger.LogDebug(c, "ping goroutine exited")
				wg.Done()
			}()

			// 心跳和流共用生命周期，长会话中途停止心跳会导致下游先超时。
			for {
				select {
				case <-pingTimer.C:
					var err error
					func() {
						writeMutex.Lock()
						defer writeMutex.Unlock()
						if ctx.Err() != nil || (info.RelayFormat == types.RelayFormatOpenAIResponses && info.StreamStatus.ResponseOutcome() != "") {
							return
						}
						err = PingData(c)
						if err == nil {
							logger.LogDebug(c, "ping data sent")
						}
					}()
					if err != nil {
						logger.LogError(c, common.LogText("ping data error: %s", err.Error()))
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
						return
					}
					pingTimer.Reset(pingInterval)
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				case <-c.Request.Context().Done():
					// 监听客户端断开连接
					return
				}
			}
		})
	}

	dataChan := make(chan string, 10)
	sr := newStreamResult(info.StreamStatus)

	wg.Add(1)
	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				logger.LogError(c, common.LogText("data handler goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("handler panic: %v", r))
			}
			stop()
			wg.Done()
		}()
		for data := range dataChan {
			sr.reset()
			func() {
				writeMutex.Lock()
				defer writeMutex.Unlock()
				dataHandler(data, sr)
			}()
			if sr.IsStopped() {
				return
			}
		}
	})

	// Scanner goroutine with improved error handling
	wg.Add(1)
	common.RelayCtxGo(ctx, func() {
		defer func() {
			close(dataChan)
			if r := recover(); r != nil {
				logger.LogError(c, common.LogText("scanner goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("scanner panic: %v", r))
			}
			stop()
			logger.LogDebug(c, "scanner goroutine exited")
			wg.Done()
		}()

		for scanner.Scan() {
			// 检查是否需要停止
			select {
			case <-stopChan:
				return
			case <-ctx.Done():
				return
			default:
			}

			data := scanner.Text()
			logger.LogDebug(c, "stream scanner data: %s", data)

			data, hasDataPrefix := strings.CutPrefix(data, "data:")
			data = strings.TrimSpace(data)
			// Responses 排队时上游可能只发送 SSE 注释或空行，不能无限续占并发名额。
			if info.RelayFormat != types.RelayFormatOpenAIResponses || (hasDataPrefix && data != "") {
				ticker.Reset(streamingTimeout)
			}
			// 上游 ping 证明连接仍然活跃，可续期空闲计时，但不占用首包时间或事件计数。
			if info.RelayFormat == types.RelayFormatOpenAIResponses && hasDataPrefix &&
				strings.Contains(data, `"ping"`) && ojson.Get(data, "type").Str == "ping" {
				continue
			}
			if !hasDataPrefix && data != "[DONE]" {
				field, _, _ := strings.Cut(data, ":")
				sseField := field == "" || field == "event" || field == "id" || field == "retry"
				if info.ReceivedResponseCount == receivedBefore && !sseField && nonEventText.Len() < maxNonEventText {
					if nonEventText.Len() > 0 {
						nonEventText.WriteByte('\n')
					}
					nonEventText.WriteString(data[:min(len(data), maxNonEventText-nonEventText.Len())])
				}
				continue
			}
			if data == "" {
				continue
			}
			if data != "[DONE]" {
				if info.IsFirstResponsePending() && (cfg.isFirstResponse == nil || cfg.isFirstResponse(data)) {
					info.SetFirstResponseTime()
				}
				info.ReceivedResponseCount++

				select {
				case dataChan <- data:
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				}
			} else {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				logger.LogDebug(c, "received [DONE], stopping scanner")
				return
			}
		}

		// Closing the upstream body is part of stopping the scanner. Its EOF or
		// read error must not replace the actual stop reason or add a false error.
		if ctx.Err() != nil {
			return
		}
		if err := scanner.Err(); err != nil {
			if err != io.EOF {
				logger.LogError(c, common.LogText("scanner error: %s", err.Error()))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
			}
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	})

	// 主循环等待完成或超时
	select {
	case <-ticker.C:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
	case <-stopChan:
		// EndReason already set by the goroutine that triggered stopChan
	case <-c.Request.Context().Done():
		// 客户端断开：立即 cleanup 关闭上游 resp.Body，解除 scanner 阻塞并让上游停止生成，
		// 避免为已放弃的请求继续消费上游 token。
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
	}

	cleanup()
	if info.ReceivedResponseCount == receivedBefore {
		info.StreamStatus.MarkNoEvent(strings.ToValidUTF8(nonEventText.String(), ""), c.Writer.Size())
	}
	// All stream goroutines have joined. Done from a successfully delivered
	// protocol completion can now correct a cancellation that won while its
	// callback was still running. Bare EOF and failed writes never qualify.
	if sr.done && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) &&
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone &&
		errors.Is(info.StreamStatus.EndError, context.Canceled) && !info.StreamStatus.HasErrors() {
		info.StreamStatus.EndReason = relaycommon.StreamEndReasonDone
		info.StreamStatus.EndError = nil
	}
	if info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() {
		logger.LogInfo(c, common.LogText("stream ended: %s", info.StreamStatus.Summary()))
	} else {
		logger.LogError(c, common.LogText("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	}
}
