package service

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

var ErrChannelCapacity = errors.New("all eligible channels are at their concurrency limit")
var ErrChannelCapacityStore = errors.New("channel concurrency store unavailable")

const channelLeaseKey = "channel_capacity_lease"

// ReleaseChannelCapacity 释放当前请求持有的渠道容量，可在重试与中间件退出时重复调用。
func ReleaseChannelCapacity(c *gin.Context) {
	if value, ok := c.Get(ginKeyPendingAffinity); ok && value != nil {
		value.(*pendingAffinity).release()
		c.Set(ginKeyPendingAffinity, nil)
	}
	releaseRequestCapacity(c, channelLeaseKey)
}

// AcquireChannelCapacity 为当前请求占用渠道容量；同一预选渠道不会重复占用。
func AcquireChannelCapacity(c *gin.Context, channel *model.Channel) (bool, error) {
	limit := channel.GetSetting().MaxConcurrency
	if limit <= 0 {
		ReleaseChannelCapacity(c)
		return true, nil
	}
	owner := strconv.Itoa(channel.Id)
	key := fmt.Sprintf("channel:concurrency:{%s}", owner)
	accepted, err := acquireRequestCapacity(c, channelLeaseKey, owner, key, limit)
	if errors.Is(err, ErrRequestCapacityStore) {
		return false, fmt.Errorf("%w: %v", ErrChannelCapacityStore, err)
	}
	return accepted, err
}

// ChannelCapacityError 将容量耗尽与存储故障映射为稳定的传输错误。
func ChannelCapacityError(err error) *ChannelSelectError {
	if errors.Is(err, ErrChannelCapacity) {
		return &ChannelSelectError{StatusCode: http.StatusTooManyRequests, Code: types.ErrorCode("channel_concurrency_limit"), Message: ErrChannelCapacity.Error()}
	}
	return &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeGetChannelFailed, Message: "channel concurrency store unavailable"}
}
