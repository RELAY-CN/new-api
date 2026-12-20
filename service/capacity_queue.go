package service

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

var (
	errQueueFull   = errors.New("concurrency queue full")
	userWaiters    = capacityQueue{limit: 20}
	channelWaiters = capacityQueue{limit: 100}
)

const capacityWait = 30 * time.Second

type capacityQueue struct {
	sync.Mutex
	limit   int
	waiters map[int][]chan struct{}
}

// 一个请求可以等待多个可用渠道，释放时只唤醒一个尚未收到通知的请求。
func (q *capacityQueue) wake(id int) {
	q.Lock()
	defer q.Unlock()
	for _, ready := range q.waiters[id] {
		select {
		case ready <- struct{}{}:
			return
		default:
		}
	}
}

func (q *capacityQueue) wait(ctx context.Context, ids []int, timeout time.Duration, try func() bool) error {
	q.Lock()
	if q.waiters == nil {
		q.waiters = make(map[int][]chan struct{})
	}
	ready := make(chan struct{}, 1)
	registered := make([]int, 0, len(ids))
	for _, id := range ids {
		if len(q.waiters[id]) < q.limit && !slices.Contains(registered, id) {
			q.waiters[id] = append(q.waiters[id], ready)
			registered = append(registered, id)
		}
	}
	q.Unlock()
	if len(registered) == 0 {
		return errQueueFull
	}
	defer func() {
		q.Lock()
		defer q.Unlock()
		for _, id := range registered {
			queue := q.waiters[id]
			if i := slices.Index(queue, ready); i >= 0 {
				queue = slices.Delete(queue, i, i+1)
			}
			if len(queue) == 0 {
				delete(q.waiters, id)
			} else {
				q.waiters[id] = queue
			}
		}
	}()
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// 注册后立即复查，覆盖首次失败到入队之间的释放。定时复查处理配置变化和远端租约过期。
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := deadline.Err(); err != nil {
			return err
		}
		if try() {
			return nil
		}
		select {
		case <-deadline.Done():
			return deadline.Err()
		case <-ready:
		case <-ticker.C:
		}
	}
}

func WaitForUserConcurrency(c *gin.Context, id int) error {
	err := AcquireUserConcurrency(c, id)
	if !errors.Is(err, ErrUserConcurrencyLimit) {
		return err
	}
	waitErr := userWaiters.wait(c.Request.Context(), []int{id}, capacityWait, func() bool {
		err = AcquireUserConcurrency(c, id)
		return !errors.Is(err, ErrUserConcurrencyLimit)
	})
	if errors.Is(waitErr, context.Canceled) {
		return waitErr
	}
	return err
}

func WaitForChannelCapacity(c *gin.Context, channel *model.Channel) (bool, error) {
	// WebSocket 后续请求已校验并恢复连接的密钥，等待期间也不能换账号。
	fingerprint := model.ChannelKeyFingerprint(common.GetContextKeyString(c, constant.ContextKeyChannelKey))
	ok, err := acquireChannelCapacity(c, channel, fingerprint)
	if ok || err != nil {
		return ok, err
	}
	waitErr := channelWaiters.wait(c.Request.Context(), []int{channel.Id}, capacityWait, func() bool {
		ok, err = acquireChannelCapacity(c, channel, fingerprint)
		return ok || err != nil
	})
	if errors.Is(waitErr, context.Canceled) {
		return false, waitErr
	}
	return ok, err
}

// WaitForChannel 只有所有候选都满时才排队，唤醒后按原分组和优先级重新选路。
func WaitForChannel(c *gin.Context, name string, param *RetryParam) (*model.Channel, string, *ChannelSelectError) {
	var ch *model.Channel
	var group string
	var selectionErr *ChannelSelectError
	initial := *param
	index := c.GetInt(string(constant.ContextKeyAutoGroupIndex))
	try := func() bool {
		*param = initial
		if param.TokenGroup == "auto" {
			common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, index)
		}
		ch, group, selectionErr = SelectChannelForRequest(c, name, param)
		return selectionErr == nil || selectionErr.Code != "channel_concurrency_limit"
	}
	if !try() {
		if err := channelWaiters.wait(c.Request.Context(), param.fullChannels, capacityWait, try); errors.Is(err, context.Canceled) {
			return nil, group, ChannelCapacityError(err)
		}
	}
	return ch, group, selectionErr
}

func notifyCapacityRelease(lease *requestCapacityLease) {
	id, err := strconv.Atoi(lease.owner)
	if err != nil {
		return
	}
	if lease.requestKey == sharedConcurrencyGlobalKey {
		userWaiters.wake(id)
	} else {
		channelWaiters.wake(id)
	}
}
