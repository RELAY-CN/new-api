package middleware

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/semaphore"
)

const smallBodyBytes = common.SmallRequestBodyBytes

var errBodyQueueFull = errors.New("request body queue full")

func waitForRelayBudget(ctx context.Context, budget *semaphore.Weighted, weight int64, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if budget.TryAcquire(weight) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := budget.Acquire(ctx, weight); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errBodyQueueFull
		}
		return err
	}
	return nil
}

// 限制可重试请求原文的总量，给解析、协议转换和 Go 运行时留出空间。
// 在首次读取时才占用预算，未认证请求不占名额，未知长度只先读取小块。
type budgetedBody struct {
	io.ReadCloser
	ctx                        context.Context
	budget                     *semaphore.Weighted
	capacity, size, read, held int64
}

func (body *budgetedBody) Read(p []byte) (int, error) {
	if body.held == 0 {
		if body.size < 0 && body.read < smallBodyBytes {
			n, err := body.ReadCloser.Read(p[:min(int64(len(p)), smallBodyBytes-body.read)])
			body.read += int64(n)
			return n, err
		}
		weight := body.capacity
		if body.size > 0 {
			weight = min(body.capacity, body.size)
		}
		if err := waitForRelayBudget(body.ctx, body.budget, weight, 2*time.Minute); err != nil {
			return 0, err
		}
		body.held = weight
	}
	return body.ReadCloser.Read(p)
}

var bodyBudgetBytes = int64(common.GetEnvOrDefault("REQUEST_BODY_BUDGET_MB", 32)) << 20
var bodyBudget = semaphore.NewWeighted(bodyBudgetBytes)
var smallRelayLimit = common.GetEnvOrDefault("RELAY_MAX_SMALL_REQUESTS", 0)
var smallRelaySlots = semaphore.NewWeighted(int64(smallRelayLimit))

func acquireSmallRelaySlot(c *gin.Context) bool {
	if err := waitForRelayBudget(c.Request.Context(), smallRelaySlots, 1, 30*time.Second); err != nil {
		abortWithOpenAiMessage(c, http.StatusTooManyRequests, "relay request queue full", "relay_request_queue_full")
		return false
	}
	return true
}

// RelayRequestBudget 让小请求在建立用户和路由上下文前等待，大请求只在首次读正文时占用预算。
func RelayRequestBudget() gin.HandlerFunc {
	return func(c *gin.Context) {
		size := c.Request.ContentLength
		if size >= 0 && size <= smallBodyBytes {
			if smallRelayLimit > 0 && c.Request.Method == http.MethodPost {
				if !acquireSmallRelaySlot(c) {
					return
				}
				defer smallRelaySlots.Release(1)
			}
		} else if bodyBudgetBytes > 0 && c.Request.Body != nil && c.Request.Body != http.NoBody {
			body := &budgetedBody{ReadCloser: c.Request.Body, ctx: c.Request.Context(), size: size, capacity: bodyBudgetBytes, budget: bodyBudget}
			c.Request.Body = body
			defer func() {
				if body.held > 0 {
					body.budget.Release(body.held)
				}
			}()
		}
		c.Next()
	}
}

// BodyStorageCleanup 请求处理完成后自动清理磁盘和内存缓存。
func BodyStorageCleanup() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			// 请求结束后清理存储
			common.CleanupBodyStorage(c)

			// 清理文件缓存（URL 下载的文件等）
			service.CleanupFileSources(c)
		}()
		c.Next()
	}
}
