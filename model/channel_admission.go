package model

import (
	"errors"
	"sort"

	"github.com/QuantumNous/new-api/common"
)

// ChannelAdmission 原子地占用候选渠道；返回 false 时继续选择，不消耗上游重试次数。
type ChannelAdmission func(*Channel) (bool, error)

// PickWeightedChannel 为同优先级的只读插件候选复用缓存选渠的权重规则。
func PickWeightedChannel(channels []*Channel) (*Channel, error) {
	if len(channels) == 0 {
		return nil, errors.New("no channel found")
	}
	return selectAdmittedChannel(channels, 0, false, nil)
}

func selectAdmittedChannel(channels []*Channel, retry int, databaseWeights bool, admission []ChannelAdmission) (*Channel, error) {
	priorities := make([]int64, 0)
	seen := make(map[int64]bool)
	for _, channel := range channels {
		priority := channel.GetPriority()
		if !seen[priority] {
			seen[priority] = true
			priorities = append(priorities, priority)
		}
	}
	if len(priorities) == 0 {
		return nil, nil
	}
	sort.Slice(priorities, func(i, j int) bool { return priorities[i] > priorities[j] })
	// 先固定原始优先级，再排除满载渠道，避免过滤后重排跳过可用层级。
	for _, priority := range priorities[min(max(retry, 0), len(priorities)-1):] {
		var candidates []*Channel
		for _, channel := range channels {
			if channel.GetPriority() == priority {
				candidates = append(candidates, channel)
			}
		}
		for len(candidates) > 0 {
			sum, factor, offset := 0, 1, 0
			for _, channel := range candidates {
				sum += channel.GetWeight()
			}
			if databaseWeights {
				offset = 10
			} else if sum == 0 {
				offset = 100
			} else if sum/len(candidates) < 10 {
				factor = 100
			}
			weight := common.GetRandomInt(sum*factor + len(candidates)*offset)
			for i, channel := range candidates {
				weight -= channel.GetWeight()*factor + offset
				if weight >= 0 {
					continue
				}
				if len(admission) == 0 || admission[0] == nil {
					return channel, nil
				}
				accepted, err := admission[0](channel)
				if err != nil || accepted {
					return channel, err
				}
				candidates = append(candidates[:i], candidates[i+1:]...)
				break
			}
		}
	}
	return nil, nil
}
