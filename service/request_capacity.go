package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

var ErrRequestCapacityStore = errors.New("request concurrency store unavailable")

const requestCapacityLeaseTTL = time.Minute

var requestCapacity = struct {
	sync.Mutex
	counts map[string]int
}{counts: make(map[string]int)}

// Redis 使用服务端时间统一判断租约，避免多实例时钟偏差。
var acquireRequestCapacityLease = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
for i, key in ipairs(KEYS) do
  redis.call('ZREMRANGEBYSCORE', key, '-inf', now)
  local limit = tonumber(ARGV[2+i])
  if limit > 0 and redis.call('ZCARD', key) >= limit then return -i end
end
for _, key in ipairs(KEYS) do
  redis.call('ZADD', key, now + tonumber(ARGV[2]), ARGV[1])
  redis.call('PEXPIRE', key, ARGV[2])
end
return 1`)

var renewRequestCapacityLease = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
for _, key in ipairs(KEYS) do
  local expires = redis.call('ZSCORE', key, ARGV[1])
  if not expires or tonumber(expires) <= now then return 0 end
end
for _, key in ipairs(KEYS) do
  redis.call('ZADD', key, 'XX', now + tonumber(ARGV[2]), ARGV[1])
  redis.call('PEXPIRE', key, ARGV[2])
end
return 1`)

type requestCapacityLease struct {
	mu              sync.Mutex
	owner           string
	requestKey      string
	keyIndex        int
	keyFingerprint  string
	parent          context.Context
	requestCtx      context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	generation      uint64
	transferPending bool
	released        bool
	stop            func()
	stopOnCancel    func() bool
}

// 交接前先保护两层租约，避免旧用户上下文取消时提前释放渠道名额。
func prepareRequestCapacityTransfer(c *gin.Context, contextKey string) *requestCapacityLease {
	value, exists := c.Get(contextKey)
	lease, ok := value.(*requestCapacityLease)
	if !exists || !ok {
		return nil
	}
	lease.mu.Lock()
	if !lease.released {
		lease.transferPending = true
	}
	lease.mu.Unlock()
	return lease
}

// registerRequestCapacityLease 将租约绑定到 Gin 请求，并在请求取消时幂等释放。
// Redis 租约会把请求上下文替换为可取消子上下文，释放时由
// releaseRequestCapacity 恢复原始上下文。
func registerRequestCapacityLease(c *gin.Context, contextKey string, lease *requestCapacityLease) {
	c.Set(contextKey, lease)
	if c.Request == nil {
		return
	}
	parent := c.Request.Context()
	if lease.parent != nil {
		parent = lease.parent
	}
	lease.mu.Lock()
	lease.parent = parent
	lease.generation++
	generation := lease.generation
	lease.stopOnCancel = context.AfterFunc(parent, func() { stopRequestCapacityLease(lease, generation) })
	lease.mu.Unlock()
}

// transferRequestCapacityLease 把原租约直接交给独立提交阶段，避免释放后重新申请产生并发空窗。
func transferRequestCapacityLease(c *gin.Context, lease *requestCapacityLease) bool {
	parent := c.Request.Context()
	lease.mu.Lock()
	if lease.released {
		lease.mu.Unlock()
		return false
	}
	previousCancel := lease.stopOnCancel
	previousRequestCancel := lease.cancel
	lease.generation++
	lease.parent = parent
	requestContext, cancelRequest := context.WithCancel(parent)
	lease.requestCtx = requestContext
	lease.cancel = cancelRequest
	generation := lease.generation
	lease.stopOnCancel = context.AfterFunc(parent, func() { stopRequestCapacityLease(lease, generation) })
	lease.transferPending = false
	lease.mu.Unlock()

	if previousCancel != nil {
		previousCancel()
	}
	if previousRequestCancel != nil {
		previousRequestCancel()
	}
	c.Request = c.Request.WithContext(requestContext)
	return true
}

func stopRequestCapacityLease(lease *requestCapacityLease, generation uint64) {
	lease.mu.Lock()
	if lease.released || lease.generation != generation {
		lease.mu.Unlock()
		return
	}
	if lease.transferPending {
		lease.mu.Unlock()
		return
	}
	lease.released = true
	lease.generation++
	stopOnCancel, stop, cancel, done := lease.stopOnCancel, lease.stop, lease.cancel, lease.done
	lease.stopOnCancel = nil
	lease.mu.Unlock()

	if stopOnCancel != nil {
		stopOnCancel()
	}
	if cancel != nil {
		cancel()
	}
	if done != nil {
		close(done)
	}
	if stop != nil {
		stop()
		notifyCapacityRelease(lease)
	}
}

func startRequestCapacityLeaseRenewal(
	lease *requestCapacityLease,
	renew func(context.Context) (bool, error),
	label string,
) {
	go func() {
		ticker := time.NewTicker(requestCapacityLeaseTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-lease.done:
				return
			case <-ticker.C:
				lease.mu.Lock()
				requestCtx, cancelRequest, generation := lease.requestCtx, lease.cancel, lease.generation
				lease.mu.Unlock()
				if requestCtx == nil || requestCtx.Err() != nil {
					lease.mu.Lock()
					transferred := !lease.released && (lease.transferPending || lease.generation != generation)
					lease.mu.Unlock()
					if transferred {
						continue
					}
					return
				}
				ctx, cancel := context.WithTimeout(requestCtx, 5*time.Second)
				ok, err := renew(ctx)
				cancel()
				lease.mu.Lock()
				transferred := lease.released || lease.generation != generation
				lease.mu.Unlock()
				if transferred {
					continue
				}
				if err != nil || !ok {
					// 租约无法续期时取消上游，避免超出跨实例并发上限。
					common.SysError(fmt.Sprintf("renew %s concurrency lease failed: error=%v", label, err))
					if cancelRequest != nil {
						cancelRequest()
					}
					return
				}
			}
		}
	}()
}

// 同一个租约原子占用渠道和账号，续期、异步交接与释放也保持一致。上限 0 仍统计使用量。
func acquireRequestCapacity(c *gin.Context, lease *requestCapacityLease, limit, keyLimit int) (bool, error) {
	if c.Request != nil && c.Request.Context().Err() != nil {
		return false, c.Request.Context().Err()
	}
	keys := []string{lease.requestKey}
	if lease.keyFingerprint != "" {
		keys = append(keys, lease.requestKey+":"+lease.keyFingerprint)
	}
	if !common.RedisEnabled {
		requestCapacity.Lock()
		if limit > 0 && requestCapacity.counts[keys[0]] >= limit {
			requestCapacity.Unlock()
			return false, nil
		}
		if len(keys) > 1 && keyLimit > 0 && requestCapacity.counts[keys[1]] >= keyLimit {
			requestCapacity.Unlock()
			return false, errKeyCapacity
		}
		for _, key := range keys {
			requestCapacity.counts[key]++
		}
		requestCapacity.Unlock()
		lease.stop = func() {
			requestCapacity.Lock()
			defer requestCapacity.Unlock()
			for _, key := range keys {
				requestCapacity.counts[key]--
				if requestCapacity.counts[key] == 0 {
					delete(requestCapacity.counts, key)
				}
			}
		}
	} else {
		client := common.RDB
		if client == nil {
			return false, ErrRequestCapacityStore
		}
		token := uuid.NewString()
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		accepted, err := acquireRequestCapacityLease.Run(ctx, client, keys, token, requestCapacityLeaseTTL.Milliseconds(), limit, keyLimit).Int()
		cancel()
		if err != nil {
			return false, fmt.Errorf("%w: %v", ErrRequestCapacityStore, err)
		}
		if accepted == -2 {
			return false, errKeyCapacity
		}
		if accepted != 1 {
			return false, nil
		}
		lease.parent = c.Request.Context()
		requestCtx, cancelRequest := context.WithCancel(lease.parent)
		c.Request = c.Request.WithContext(requestCtx)
		done := make(chan struct{})
		lease.requestCtx = requestCtx
		lease.cancel = cancelRequest
		lease.done = done
		lease.stop = func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				for _, key := range keys {
					pipe.ZRem(ctx, key, token)
				}
				return nil
			})
			if err != nil {
				common.SysError(fmt.Sprintf("release request concurrency lease: key=%s error=%v", lease.requestKey, err))
			}
		}
		startRequestCapacityLeaseRenewal(lease, func(ctx context.Context) (bool, error) {
			ok, err := renewRequestCapacityLease.Run(ctx, client, keys, token, requestCapacityLeaseTTL.Milliseconds()).Int()
			return ok == 1, err
		}, fmt.Sprintf("request key=%s", lease.requestKey))
	}

	registerRequestCapacityLease(c, channelLeaseKey, lease)
	return true, nil
}

func releaseRequestCapacity(c *gin.Context, contextKey string) {
	if value, exists := c.Get(contextKey); exists {
		if lease, ok := value.(*requestCapacityLease); ok {
			lease.mu.Lock()
			lease.transferPending = false
			parent := lease.parent
			generation := lease.generation
			lease.mu.Unlock()
			stopRequestCapacityLease(lease, generation)
			if parent != nil && c.Request != nil {
				c.Request = c.Request.WithContext(parent)
			}
		}
		c.Set(contextKey, nil)
	}
}
