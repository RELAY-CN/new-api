package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

var ErrChannelCapacity = errors.New("all eligible channels are at their concurrency limit")
var ErrChannelCapacityStore = errors.New("channel concurrency store unavailable")
var errKeyCapacity = errors.New("key concurrency limit reached")
var errNoEnabledKeys = errors.New("no enabled keys")
var errKeySelection = errors.New("channel key selection failed")

const channelLeaseKey = "channel_capacity_lease"

// ReleaseChannelCapacity 释放当前请求持有的渠道容量，可在重试与中间件退出时重复调用。
func ReleaseChannelCapacity(c *gin.Context) {
	if value, ok := c.Get(ginKeyPendingAffinity); ok && value != nil {
		value.(*pendingAffinity).release()
		c.Set(ginKeyPendingAffinity, nil)
	}
	releaseRequestCapacity(c, channelLeaseKey)
}

func channelLease(c *gin.Context, id int) *requestCapacityLease {
	value, _ := c.Get(channelLeaseKey)
	if lease, ok := value.(*requestCapacityLease); ok && lease.owner == strconv.Itoa(id) {
		return lease
	}
	return nil
}

// SelectedChannelKey 转发必须使用准入时的账号。仅管理端测试等不经过选路的调用自行选取密钥。
func SelectedChannelKey(c *gin.Context, channel *model.Channel) (string, int, *types.NewAPIError) {
	lease := channelLease(c, channel.Id)
	if lease == nil || !channel.ChannelInfo.IsMultiKey {
		return channel.GetNextEnabledKey()
	}
	keys := channel.GetKeys()
	i := lease.keyIndex
	if i >= len(keys) || model.ChannelKeyFingerprint(keys[i]) != lease.keyFingerprint {
		return "", 0, types.NewError(model.ErrChannelKeyChanged, types.ErrorCodeChannelNoAvailableKey)
	}
	return keys[i], i, nil
}

// SelectedChannelKeyFingerprint 返回当前渠道租约已选账号的稳定指纹。
func SelectedChannelKeyFingerprint(c *gin.Context, channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	lease := channelLease(c, channel.Id)
	if lease == nil || !channel.ChannelInfo.IsMultiKey {
		return ""
	}
	return lease.keyFingerprint
}

// AcquireChannelCapacityForFingerprint 复用预选阶段的账号，避免同一请求二次随机选 Key。
func AcquireChannelCapacityForFingerprint(c *gin.Context, channel *model.Channel, fingerprint string) (bool, error) {
	return acquireChannelCapacity(c, channel, fingerprint)
}

func boundKeyIndex(channel *model.Channel, fingerprint string) int {
	keys := channel.GetKeys()
	for _, i := range channel.EnabledKeyIndices() {
		if model.ChannelKeyFingerprint(keys[i]) == fingerprint {
			return i
		}
	}
	return -1
}

func channelConcurrencyKey(owner string) string {
	return "channel:concurrency:{" + owner + "}"
}

// AcquireChannelCapacity 为当前请求占用渠道容量；同一预选渠道不会重复占用。
func AcquireChannelCapacity(c *gin.Context, channel *model.Channel) (bool, error) {
	return acquireChannelCapacity(c, channel, "")
}

// AcquireOriginTaskCapacity 续作优先使用任务记录的账号，原密钥被移除或满载时不能改用其他账号。
func AcquireOriginTaskCapacity(c *gin.Context, channel *model.Channel, key string) *ChannelSelectError {
	accepted, err := acquireChannelCapacity(c, channel, model.ChannelKeyFingerprint(key))
	if err != nil {
		return ChannelCapacityError(err)
	}
	if !accepted {
		return ChannelCapacityError(ErrChannelCapacity)
	}
	return nil
}

func acquireChannelCapacity(c *gin.Context, channel *model.Channel, fingerprint string) (bool, error) {
	if c.Request != nil && c.Request.Context().Err() != nil {
		return false, c.Request.Context().Err()
	}
	if lease := channelLease(c, channel.Id); lease != nil && (fingerprint == "" || fingerprint == lease.keyFingerprint) {
		return true, nil
	}
	releaseRequestCapacity(c, channelLeaseKey)
	limit := channel.GetSetting().MaxConcurrency
	owner := strconv.Itoa(channel.Id)
	lease := &requestCapacityLease{owner: owner, requestKey: channelConcurrencyKey(owner)}
	var keys []string
	var indices []int
	if channel.ChannelInfo.IsMultiKey {
		keys = channel.GetKeys()
		if fingerprint == "" {
			indices = channel.EnabledKeyIndices()
		} else if index := boundKeyIndex(channel, fingerprint); index >= 0 {
			indices = []int{index}
		}
		if len(indices) == 0 {
			return false, errNoEnabledKeys
		}
	}
	for {
		if len(indices) > 0 {
			index, err := channel.PickKeyIndex(indices)
			if err != nil {
				common.SysError(common.LogText("channel key selection failed: channel_id=%d, err=%v", channel.Id, err))
				return false, errKeySelection
			}
			lease.keyIndex, lease.keyFingerprint = index, model.ChannelKeyFingerprint(keys[index])
		}
		accepted, err := acquireRequestCapacity(c, lease, limit, channel.ChannelInfo.MultiKeyMaxConcurrency[lease.keyIndex])
		if errors.Is(err, ErrRequestCapacityStore) {
			return false, fmt.Errorf("%w: %v", ErrChannelCapacityStore, err)
		}
		if !errors.Is(err, errKeyCapacity) {
			return accepted, err
		}
		// 绑定会话等待原账号，新会话只在本次仍有余量的密钥中重新调度。
		if len(indices) <= 1 {
			return false, nil
		}
		pos := slices.Index(indices, lease.keyIndex)
		indices = slices.Delete(indices, pos, pos+1)
	}
}

// PopulateChannelConcurrency 读取当前页仍然有效的渠道租约，查询失败时保留未知状态。
func PopulateChannelConcurrency(ctx context.Context, channels []*model.Channel) error {
	if len(channels) == 0 {
		return nil
	}
	if !common.RedisEnabled {
		requestCapacity.Lock()
		defer requestCapacity.Unlock()
		for _, channel := range channels {
			channel.CurrentConcurrency = common.GetPointer(requestCapacity.counts[channelConcurrencyKey(strconv.Itoa(channel.Id))])
		}
		return nil
	}
	client := common.RDB
	if client == nil {
		return ErrChannelCapacityStore
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now, err := client.Time(ctx).Result()
	if err != nil {
		return err
	}
	minScore := "(" + strconv.FormatInt(now.UnixMilli(), 10)
	counts := make([]*redis.IntCmd, len(channels))
	_, err = client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, channel := range channels {
			counts[i] = pipe.ZCount(ctx, channelConcurrencyKey(strconv.Itoa(channel.Id)), minScore, "+inf")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i, channel := range channels {
		channel.CurrentConcurrency = common.GetPointer(int(counts[i].Val()))
	}
	return nil
}

// ChannelCapacityError 将容量耗尽与存储故障映射为稳定的传输错误。
func ChannelCapacityError(err error) *ChannelSelectError {
	switch {
	case errors.Is(err, ErrChannelCapacity):
		return &ChannelSelectError{StatusCode: http.StatusTooManyRequests, Code: types.ErrorCode("channel_concurrency_limit"), Message: ErrChannelCapacity.Error()}
	case errors.Is(err, ErrChannelCapacityStore):
		return &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeGetChannelFailed, Message: ErrChannelCapacityStore.Error()}
	case errors.Is(err, errNoEnabledKeys):
		return &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeChannelNoAvailableKey, Message: errNoEnabledKeys.Error()}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return &ChannelSelectError{StatusCode: http.StatusRequestTimeout, Code: "request_cancelled", Message: "request cancelled"}
	}
	return &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeGetChannelFailed, Message: errKeySelection.Error()}
}
