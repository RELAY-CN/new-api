package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

var ErrChannelCapacity = errors.New("all eligible channels are at their concurrency limit")
var ErrChannelCapacityStore = errors.New("channel concurrency store unavailable")

const channelLeaseTTL = time.Minute
const channelLeaseKey = "channel_capacity_lease"

var channelCapacity = struct {
	sync.Mutex
	counts map[int]int
}{counts: make(map[int]int)}

// 使用 Redis 时间避免实例时钟偏差；唯一租约可安全重复释放，并回收崩溃实例。
var acquireChannelLease = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[1]) then return 0 end
redis.call('ZADD', KEYS[1], now + tonumber(ARGV[3]), ARGV[2])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return 1`)

var renewChannelLease = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local expires = redis.call('ZSCORE', KEYS[1], ARGV[1])
if not expires or tonumber(expires) <= now then return 0 end
redis.call('ZADD', KEYS[1], 'XX', now + tonumber(ARGV[2]), ARGV[1])
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return 1`)

type channelLease struct {
	id           int
	parent       context.Context
	once         sync.Once
	stop         func()
	stopOnCancel func() bool
}

// ReleaseChannelCapacity 释放当前尝试的名额，可在错误、重试与中间件退出时重复调用。
func ReleaseChannelCapacity(c *gin.Context) {
	if value, exists := c.Get(channelLeaseKey); exists {
		if lease, ok := value.(*channelLease); ok {
			if lease.stopOnCancel != nil {
				lease.stopOnCancel()
			}
			lease.once.Do(lease.stop)
			if lease.parent != nil && c.Request != nil {
				c.Request = c.Request.WithContext(lease.parent)
			}
		}
		c.Set(channelLeaseKey, nil)
	}
}

// AcquireChannelCapacity 为当前请求占用渠道容量；同一预选渠道不会重复占用。
func AcquireChannelCapacity(c *gin.Context, channel *model.Channel) (bool, error) {
	if c.Request != nil && c.Request.Context().Err() != nil {
		return false, c.Request.Context().Err()
	}
	if value, exists := c.Get(channelLeaseKey); exists {
		if lease, ok := value.(*channelLease); ok && lease.id == channel.Id {
			return true, nil
		}
	}
	ReleaseChannelCapacity(c)
	limit := channel.GetSetting().MaxConcurrency
	if limit <= 0 {
		return true, nil
	}
	lease := &channelLease{id: channel.Id}
	if !common.RedisEnabled {
		channelCapacity.Lock()
		if channelCapacity.counts[channel.Id] >= limit {
			channelCapacity.Unlock()
			return false, nil
		}
		channelCapacity.counts[channel.Id]++
		channelCapacity.Unlock()
		lease.stop = func() {
			channelCapacity.Lock()
			defer channelCapacity.Unlock()
			channelCapacity.counts[channel.Id]--
			if channelCapacity.counts[channel.Id] == 0 {
				delete(channelCapacity.counts, channel.Id)
			}
		}
	} else {
		client := common.RDB
		if client == nil {
			return false, ErrChannelCapacityStore
		}
		key, token := fmt.Sprintf("channel:concurrency:{%d}", channel.Id), uuid.NewString()
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		accepted, err := acquireChannelLease.Run(ctx, client, []string{key}, limit, token, channelLeaseTTL.Milliseconds()).Int()
		cancel()
		if err != nil {
			return false, fmt.Errorf("%w: %v", ErrChannelCapacityStore, err)
		}
		if accepted == 0 {
			return false, nil
		}
		lease.parent = c.Request.Context()
		requestCtx, cancelRequest := context.WithCancel(lease.parent)
		c.Request = c.Request.WithContext(requestCtx)
		done := make(chan struct{})
		lease.stop = func() {
			close(done)
			cancelRequest()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := client.ZRem(ctx, key, token).Err(); err != nil {
				common.SysError(fmt.Sprintf("release channel concurrency lease: %v", err))
			}
		}
		go func() {
			ticker := time.NewTicker(channelLeaseTTL / 3)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-requestCtx.Done():
					return
				case <-ticker.C:
					ctx, cancel := context.WithTimeout(requestCtx, 5*time.Second)
					ok, err := renewChannelLease.Run(ctx, client, []string{key}, token, channelLeaseTTL.Milliseconds()).Int()
					cancel()
					if err != nil || ok != 1 {
						// 失去租约时终止上游，不能静默切换内存而突破跨实例上限。
						common.SysError(fmt.Sprintf("renew channel concurrency lease failed: channel=%d error=%v", channel.Id, err))
						cancelRequest()
						return
					}
				}
			}
		}()
	}
	c.Set(channelLeaseKey, lease)
	if c.Request != nil {
		parent := c.Request.Context()
		if lease.parent != nil {
			parent = lease.parent
		}
		// 租约失效只取消上游，等当前尝试退出后释放；原始请求退出则兜底回收。
		lease.stopOnCancel = context.AfterFunc(parent, func() { lease.once.Do(lease.stop) })
	}
	return true, nil
}

// ChannelCapacityError 将容量耗尽与存储故障映射为稳定的传输错误。
func ChannelCapacityError(err error) *ChannelSelectError {
	if errors.Is(err, ErrChannelCapacity) {
		return &ChannelSelectError{StatusCode: http.StatusTooManyRequests, Code: types.ErrorCode("channel_concurrency_limit"), Message: ErrChannelCapacity.Error()}
	}
	return &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeGetChannelFailed, Message: "channel concurrency store unavailable"}
}
