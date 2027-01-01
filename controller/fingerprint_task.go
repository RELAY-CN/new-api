/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package controller

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"
)

// 系统任务结果使用 TEXT，按 MySQL 的 64 KiB 上限预留序列化空间。
const maxFingerprintTaskResultBytes = 60 * 1024

type fingerprintTaskEntry struct {
	Model string `json:"model"`
	Group string `json:"group"`
	service.FingerprintResult
}

type fingerprintTaskResult struct {
	Tested    int                    `json:"tested"`
	Succeeded int                    `json:"succeeded"`
	Failed    int                    `json:"failed"`
	Entries   []fingerprintTaskEntry `json:"entries,omitempty"`
}

func runFingerprintTestTask(ctx context.Context) (fingerprintTaskResult, error) {
	abilities, err := model.GetAllEnableAbilityWithChannels()
	if err != nil {
		return fingerprintTaskResult{}, err
	}
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		return fingerprintTaskResult{}, err
	}
	groups := []string{"auto"}
	for group := range ratio_setting.GetGroupRatioCopy() {
		if group != "" && group != "all" && group != "auto" {
			groups = append(groups, group)
		}
	}
	targets := selectFingerprintTargets(abilities, channels, groups)
	channels = slices.DeleteFunc(channels, func(channel *model.Channel) bool {
		return len(targets[channel.Id]) == 0
	})
	if len(channels) == 0 {
		return fingerprintTaskResult{}, nil
	}
	userID, err := resolveChannelTestUserID(nil)
	if err != nil {
		return fingerprintTaskResult{}, err
	}

	// 和测活共用并发上限、取消和请求间隔，不改变渠道状态或响应时间。
	var result fingerprintTaskResult
	var mu sync.Mutex
	concurrency := operation_setting.GetMonitorSetting().ChannelTestConcurrency
	summary := runChannelTestWorkers(ctx, channels, concurrency, func(ctx context.Context, channel *model.Channel) channelTestSummary {
		var counts channelTestSummary
		for name, groups := range targets[channel.Id] {
			if ctx.Err() != nil {
				break
			}
			detected, err := detectChannelFingerprint(ctx, channel, userID, name, "")
			if errors.Is(err, errFingerprintUnsupported) {
				continue
			}
			counts.Tested++
			if err != nil {
				counts.Failed++
				continue
			}
			counts.Succeeded++
			mu.Lock()
			for _, group := range groups {
				result.Entries = append(result.Entries, fingerprintTaskEntry{Model: name, Group: group, FingerprintResult: *detected})
			}
			mu.Unlock()
		}
		return counts
	}, nil)
	if err := ctx.Err(); err != nil {
		return fingerprintTaskResult{}, err
	}
	result.Tested, result.Succeeded, result.Failed = summary.Tested, summary.Succeeded, summary.Failed
	if result.Failed > 0 && result.Succeeded == 0 {
		return result, common.NewMessage("No fingerprint analysis available.")
	}
	slices.SortFunc(result.Entries, func(left, right fingerprintTaskEntry) int {
		if comparison := cmp.Compare(left.Model, right.Model); comparison != 0 {
			return comparison
		}
		return cmp.Compare(left.Group, right.Group)
	})
	if err := validateFingerprintTaskResult(result); err != nil {
		return fingerprintTaskResult{}, err
	}
	return result, nil
}

// 先按模型和分组选出渠道，再合并落到同一上游的分组，避免通配渠道重复计费。
func selectFingerprintTargets(abilities []model.AbilityWithChannel, channels []*model.Channel, groups []string) map[int]map[string][]string {
	enabled := make(map[int]bool, len(channels))
	for _, channel := range channels {
		enabled[channel.Id] = channel.Status == common.ChannelStatusEnabled
	}
	type target struct{ name, group string }
	selected := make(map[target]model.Ability)
	for _, ability := range abilities {
		if !ability.Enabled || !enabled[ability.ChannelId] {
			continue
		}
		applicable := groups
		if ability.Group != "all" {
			if !slices.Contains(groups, ability.Group) {
				continue
			}
			applicable = []string{ability.Group}
		}
		for _, group := range applicable {
			key := target{ability.Model, group}
			current, exists := selected[key]
			if !exists || preferFingerprintTarget(ability.Ability, current) {
				selected[key] = ability.Ability
			}
		}
	}
	byChannel := make(map[int]map[string][]string)
	for key, ability := range selected {
		if byChannel[ability.ChannelId] == nil {
			byChannel[ability.ChannelId] = make(map[string][]string)
		}
		models := byChannel[ability.ChannelId]
		models[key.name] = append(models[key.name], key.group)
	}
	return byChannel
}

func preferFingerprintTarget(candidate, current model.Ability) bool {
	if candidate.Group != current.Group {
		return candidate.Group != "all"
	}
	if priority, old := lo.FromPtr(candidate.Priority), lo.FromPtr(current.Priority); priority != old {
		return priority > old
	}
	return candidate.ChannelId < current.ChannelId
}

func validateFingerprintTaskResult(result fingerprintTaskResult) error {
	encoded, err := common.Marshal(result)
	if err != nil {
		return err
	}
	if len(encoded) > maxFingerprintTaskResultBytes {
		return errors.New("fingerprint result exceeds the system task storage limit")
	}
	return nil
}
