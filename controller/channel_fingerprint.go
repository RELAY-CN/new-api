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
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
)

var errFingerprintUnsupported = common.NewMessage("Fingerprint checks require a text generation endpoint.")

func resolveChannelTestModel(channel *model.Channel, requestedModel string) string {
	if name := strings.TrimSpace(requestedModel); name != "" {
		return name
	}
	if channel.TestModel != nil {
		if name := strings.TrimSpace(*channel.TestModel); name != "" {
			return name
		}
	}
	if models := channel.GetModels(); len(models) > 0 {
		if name := strings.TrimSpace(models[0]); name != "" {
			return name
		}
	}
	return "gpt-4o-mini"
}

func detectChannelFingerprint(ctx context.Context, channel *model.Channel, userID int, name, endpoint string) (*service.FingerprintResult, error) {
	name = resolveChannelTestModel(channel, name)
	endpoint = normalizeChannelTestEndpoint(channel, endpoint)
	selected := constant.EndpointType(endpoint)
	if selected == "" {
		if common.IsImageGenerationModel(name) {
			return nil, errFingerprintUnsupported
		}
		selected = autoDetectTestEndpoint(channel, name)
	}
	switch selected {
	case constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic, constant.EndpointTypeGemini:
	default:
		return nil, errFingerprintUnsupported
	}

	// 一轮所有题目固定同一把启用密钥，且不推进正式流量的轮询游标。
	if channel.ChannelInfo.IsMultiKey {
		snapshot := *channel
		snapshot.ChannelInfo.MultiKeyMode = constant.MultiKeyModeRandom
		_, index, err := snapshot.GetNextEnabledKey()
		if err != nil {
			return nil, err
		}
		channel = channelForEnabledKey(&snapshot, index)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return service.DetectFingerprint(ctx, func(ctx context.Context, prompt string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		result := testChannelWithPrompt(ctx, channel, userID, name, endpoint, false, channelTestPrompt{user: prompt, fingerprint: true})
		if result.localErr != nil {
			var key string
			if result.context != nil {
				key = common.GetContextKeyString(result.context, constant.ContextKeyChannelKey)
			}
			return "", sanitizeFetchModelsError(result.localErr, key)
		}
		return result.answer, nil
	})
}

func fingerprintAnswer(format types.RelayFormat, body []byte) (string, error) {
	var text strings.Builder
	switch format {
	case types.RelayFormatOpenAI:
		var response dto.OpenAITextResponse
		if err := common.Unmarshal(body, &response); err != nil {
			return "", err
		}
		if len(response.Choices) > 0 {
			text.WriteString(response.Choices[0].Message.StringContent())
		}
	case types.RelayFormatOpenAIResponses:
		var response dto.OpenAIResponsesResponse
		if err := common.Unmarshal(body, &response); err != nil {
			return "", err
		}
		text.WriteString(relayconvert.ExtractAssistantTextFromResponses(&response))
	case types.RelayFormatClaude:
		var response dto.ClaudeResponse
		if err := common.Unmarshal(body, &response); err != nil {
			return "", err
		}
		for _, block := range response.Content {
			if block.Type == "text" {
				text.WriteString(block.GetText())
			}
		}
	case types.RelayFormatGemini:
		var response dto.GeminiChatResponse
		if err := common.Unmarshal(body, &response); err != nil {
			return "", err
		}
		if len(response.Candidates) > 0 {
			for _, part := range response.Candidates[0].Content.Parts {
				if !part.Thought {
					text.WriteString(part.Text)
				}
			}
		}
	default:
		return "", errFingerprintUnsupported
	}
	if text.Len() == 0 {
		return "", common.NewMessage("No fingerprint analysis available.")
	}
	return text.String(), nil
}
