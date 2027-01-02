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
	s := model.CurrentRequestPolicy().Monitor
	if !s.AutoTestFingerprintEnabled {
		return fingerprintTaskResult{}, nil
	}
	channels, names, err := scheduledTestChannels(s.FingerprintTestTargets)
	if err != nil {
		return fingerprintTaskResult{}, err
	}
	channels = slices.DeleteFunc(channels, func(channel *model.Channel) bool {
		return channel.Status != common.ChannelStatusEnabled
	})
	if len(channels) == 0 {
		return fingerprintTaskResult{}, nil
	}
	userID, err := resolveChannelTestUserID(nil)
	if err != nil {
		return fingerprintTaskResult{}, err
	}

	// 显式选中的每个渠道模型都要采样，展示时才按分组优先级择优。
	var result fingerprintTaskResult
	var successes []fingerprintDetection
	var mu sync.Mutex
	summary := runChannelTestWorkers(ctx, channels, s.FingerprintTestConcurrency, func(ctx context.Context, channel *model.Channel) channelTestSummary {
		var counts channelTestSummary
		for _, name := range names[channel.Id] {
			if ctx.Err() != nil {
				break
			}
			detected, err := detectChannelFingerprint(ctx, channel, userID, name, "", s.FingerprintOptions)
			if errors.Is(err, errFingerprintUnsupported) {
				continue
			}
			counts.Tested++
			if err != nil || detected.Probability == nil {
				counts.Failed++
				continue
			}
			counts.Succeeded++
			mu.Lock()
			successes = append(successes, fingerprintDetection{channel: channel, model: name, result: detected.FingerprintResult})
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
	result.Entries = fingerprintEntries(successes)
	if _, err := encodeFingerprintTaskResult(result); err != nil {
		return fingerprintTaskResult{}, err
	}
	return result, nil
}

type fingerprintDetection struct {
	channel *model.Channel
	model   string
	result  service.FingerprintResult
}

// 手动检测只记录有校准概率的成功摘要，单独的任务类型避免推迟下一轮调度。
func saveManualFingerprint(ctx context.Context, channel *model.Channel, name string, detected service.FingerprintResult) error {
	if detected.Probability == nil || channel.Status != common.ChannelStatusEnabled {
		return nil
	}
	entries := fingerprintEntries([]fingerprintDetection{{channel: channel, model: name, result: detected}})
	if len(entries) == 0 {
		return nil
	}
	result := fingerprintTaskResult{Tested: 1, Succeeded: 1, Entries: entries}
	encoded, err := encodeFingerprintTaskResult(result)
	if err != nil {
		return err
	}
	id, err := model.GenerateSystemTaskID()
	if err != nil {
		return err
	}
	return model.DB.WithContext(ctx).Create(&model.SystemTask{
		TaskID: id, Type: model.SystemTaskTypeManualFingerprint,
		Status: model.SystemTaskStatusSucceeded, Result: string(encoded),
	}).Error
}

// 同一份成功结果可服务多个分组。明确分组优先于通配分组，同优先级按渠道 ID 稳定选择。
func fingerprintEntries(successes []fingerprintDetection) []fingerprintTaskEntry {
	groups := []string{"auto"}
	for group := range ratio_setting.GetGroupRatioCopy() {
		if group != "" && group != "all" && group != "auto" {
			groups = append(groups, group)
		}
	}
	type target struct{ name, group string }
	selected := make(map[target]fingerprintDetection)
	for _, detection := range successes {
		ch := detection.channel
		channelGroups := ch.GetGroups()
		for _, group := range groups {
			exact := slices.Contains(channelGroups, group)
			if !exact && !slices.Contains(channelGroups, "all") {
				continue
			}
			key := target{detection.model, group}
			current := selected[key].channel
			if current == nil || preferFingerprintTarget(ch, current, group) {
				selected[key] = detection
			}
		}
	}
	entries := make([]fingerprintTaskEntry, 0, len(selected))
	for key, detection := range selected {
		entries = append(entries, fingerprintTaskEntry{Model: key.name, Group: key.group, FingerprintResult: detection.result})
	}
	slices.SortFunc(entries, func(left, right fingerprintTaskEntry) int {
		return cmp.Or(cmp.Compare(left.Model, right.Model), cmp.Compare(left.Group, right.Group))
	})
	return entries
}

func preferFingerprintTarget(candidate, current *model.Channel, group string) bool {
	if exact := slices.Contains(candidate.GetGroups(), group); exact != slices.Contains(current.GetGroups(), group) {
		return exact
	}
	if priority, old := lo.FromPtr(candidate.Priority), lo.FromPtr(current.Priority); priority != old {
		return priority > old
	}
	return candidate.Id < current.Id
}

func encodeFingerprintTaskResult(result fingerprintTaskResult) ([]byte, error) {
	encoded, err := common.Marshal(result)
	if err != nil {
		return nil, err
	}
	if len(encoded) > maxFingerprintTaskResultBytes {
		return nil, errors.New("fingerprint result exceeds the system task storage limit")
	}
	return encoded, nil
}
