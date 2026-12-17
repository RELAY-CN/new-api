package model

import (
	"cmp"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"sync"

	"github.com/samber/hot"
)

// ChannelAdmission 原子地占用候选渠道；返回 false 时继续选择，不消耗上游重试次数。
type ChannelAdmission func(*Channel) (bool, error)

// PickWeightedChannel 为同优先级的只读插件候选复用缓存选渠的权重规则。
func PickWeightedChannel(channels []*Channel) (*Channel, error) {
	if len(channels) == 0 {
		return nil, errors.New("no channel found")
	}
	return selectAdmittedChannel("", "", slices.Clone(channels), 0, nil)
}

func selectAdmittedChannel(group, model string, channels []*Channel, retry int, admission []ChannelAdmission) (*Channel, error) {
	// 固定同分顺序，数据库返回顺序和缓存刷新都不应改变轮转结果。
	slices.SortFunc(channels, func(a, b *Channel) int {
		return cmp.Or(cmp.Compare(b.GetPriority(), a.GetPriority()), cmp.Compare(a.Id, b.Id))
	})
	for len(channels) > 0 {
		n := 1
		for n < len(channels) && channels[n].GetPriority() == channels[0].GetPriority() {
			n++
		}
		candidates := channels[:n:n]
		channels = channels[n:]
		if retry > 0 && len(channels) > 0 {
			retry--
			continue
		}
		for len(candidates) > 0 {
			i, accepted, err := admitWeightedChannel(group, model, candidates, admission)
			if err != nil {
				return nil, err
			}
			if accepted {
				return candidates[i], nil
			}
			candidates = slices.Delete(candidates, i, i+1)
		}
	}
	return nil, nil
}

// 分组、模型和同级候选共同决定轮转进度。限制候选组合数，避免重试组合常驻内存。
type rotationKey struct {
	group, model, members string
	priority              int64
}

var rotationMu sync.Mutex
var rotations = hot.NewHotCache[rotationKey, []int64](hot.LRU, 4096).Build()

func admitWeightedChannel(group, model string, candidates []*Channel, admission []ChannelAdmission) (int, bool, error) {
	var admit ChannelAdmission
	if len(admission) > 0 {
		admit = admission[0]
	}
	if len(candidates) == 1 {
		if admit == nil {
			return 0, true, nil
		}
		ok, err := admit(candidates[0])
		return 0, ok, err
	}
	key := rotationKey{group: group, model: model, priority: candidates[0].GetPriority()}
	members := make([]byte, 0, 4*len(candidates))
	var offset int64
	for _, ch := range candidates {
		w := ch.GetWeight()
		if w < 0 || int64(w) >= math.MaxInt64/2/int64(len(candidates)) {
			return 0, false, errors.New("channel weight out of range")
		}
		if w == 0 {
			offset = 1
		}
		members = binary.AppendUvarint(members, uint64(ch.Id))
		members = binary.AppendUvarint(members, uint64(w))
	}
	key.members = string(members)
	// 平滑加权轮询只在进程内更新分数，准入和外部 I/O 在解锁后执行。
	rotationMu.Lock()
	scores, found, err := rotations.Get(key)
	if err != nil {
		rotationMu.Unlock()
		return 0, false, err
	}
	if !found {
		scores = make([]int64, len(candidates))
		rotations.Set(key, scores)
	}
	best := 0
	var total int64
	for i, ch := range candidates {
		weight := int64(ch.GetWeight()) + offset
		total += weight
		scores[i] += weight
		if scores[i] > scores[best] {
			best = i
		}
	}
	scores[best] -= total
	rotationMu.Unlock()
	if admit == nil {
		return best, true, nil
	}
	ok, err := admit(candidates[best])
	if !ok || err != nil {
		// 只撤销本次增量，保留并发选路的进度。排队复查不能消耗新会话份额。
		rotationMu.Lock()
		scores[best] += total
		for i, ch := range candidates {
			scores[i] -= int64(ch.GetWeight()) + offset
		}
		rotationMu.Unlock()
	}
	return best, ok, err
}
