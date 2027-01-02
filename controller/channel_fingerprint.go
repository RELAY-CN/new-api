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
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

var errFingerprintUnsupported = common.NewMessage("Fingerprint checks require a text generation endpoint.")

// 单独匹配参数名，避免将 "upstream model not supported" 误判为不支持流式。
var fingerprintStreamParameter = regexp.MustCompile(`\bstream(?:ing)?\b|流式`)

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

func detectChannelFingerprint(ctx context.Context, channel *model.Channel, userID int, name, endpoint string, options operation_setting.FingerprintOptions) (*service.FingerprintReport, error) {
	if !slices.Contains(normalizeModelNames(channel.GetModels()), name) {
		return nil, common.NewMessage("Invalid parameters")
	}
	endpoint = normalizeChannelTestEndpoint(channel, endpoint)
	selected := constant.EndpointType(endpoint)
	if selected == "" {
		if common.IsImageGenerationModel(name) {
			return nil, errFingerprintUnsupported
		}
		selected = autoDetectTestEndpoint(channel, name)
		if selected == constant.EndpointTypeOpenAI && common.IsOpenAIResponseOnlyModel(name) {
			selected = constant.EndpointTypeOpenAIResponse
			endpoint = string(selected)
		}
	}
	switch selected {
	case constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic, constant.EndpointTypeGemini:
	default:
		return nil, errFingerprintUnsupported
	}
	useWS := false
	if options.WebSocket && (endpoint == "" || selected == constant.EndpointTypeOpenAIResponse) {
		useWS, _ = model.ChannelSatisfiesFilters(channel, name, []appdto.ChannelFilter{{Kind: appdto.FilterResponsesWebSocket}})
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
	return service.DetectFingerprint(ctx, name, options, func(ctx context.Context, input service.FingerprintPrompt) (service.FingerprintReply, error) {
		prompt := channelTestPrompt{user: input.Text, fingerprint: true, websocket: useWS}
		if input.Image {
			data, err := fingerprintPromptImage(input.Text)
			if err != nil {
				return service.FingerprintReply{}, err
			}
			prompt.image = data
			prompt.user = "Read the integer selection task in the image and return the requested JSON array."
		}
		// 每份样本单独使用请求上下文与渠道副本，避免适配器并发写入同一对象。
		snapshot := *channel
		result := sampleChannelFingerprint(ctx, &snapshot, userID, name, endpoint, options.Stream, prompt)
		if result.localErr != nil {
			var key string
			if result.context != nil {
				key = common.GetContextKeyString(result.context, constant.ContextKeyChannelKey)
			}
			return service.FingerprintReply{}, sanitizeFetchModelsError(result.localErr, key)
		}
		return service.FingerprintReply{Text: result.answer, PromptTokens: result.promptTokens}, nil
	})
}

func sampleChannelFingerprint(ctx context.Context, channel *model.Channel, userID int, name, endpoint string, stream bool, prompt channelTestPrompt) testResult {
	if err := ctx.Err(); err != nil {
		return testResult{localErr: err}
	}
	if prompt.websocket {
		result := testChannelWithPrompt(ctx, channel, userID, name, string(constant.EndpointTypeOpenAIResponse), true, prompt)
		var apiErr *types.NewAPIError
		if !errors.As(result.localErr, &apiErr) || !unsupportedFingerprintTransport(apiErr.StatusCode) || ctx.Err() != nil {
			return result
		}
		prompt.websocket = false
	}
	result := testChannelWithPrompt(ctx, channel, userID, name, endpoint, stream, prompt)
	if result.localErr == nil || ctx.Err() != nil {
		return result
	}
	// 仅在上游明确不支持所用接口或流式参数时重试。鉴权、限流、超时和已返回的采样不会重发。
	message := strings.ToLower(result.localErr.Error())
	if unsupportedFingerprintTransport(result.upstreamStatus) && !strings.Contains(message, "model") && !strings.Contains(message, "模型") &&
		channel.Type != constant.ChannelTypeCodex && endpoint == string(constant.EndpointTypeOpenAIResponse) && !common.IsOpenAIResponseOnlyModel(name) {
		return testChannelWithPrompt(ctx, channel, userID, name, string(constant.EndpointTypeOpenAI), false, prompt)
	}
	if stream && (result.upstreamStatus == http.StatusBadRequest || result.upstreamStatus == http.StatusUnprocessableEntity) {
		if fingerprintStreamParameter.MatchString(message) && (strings.Contains(message, "not support") || strings.Contains(message, "unsupported") || strings.Contains(message, "must be false") || strings.Contains(message, "不支持")) {
			return testChannelWithPrompt(ctx, channel, userID, name, endpoint, false, prompt)
		}
	}
	return result
}

func unsupportedFingerprintTransport(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusUpgradeRequired || status == http.StatusNotImplemented
}

// 使用同一份英文题面测试视觉输入。内置等宽字形使无系统字体的容器也能生成 PNG。
func fingerprintPromptImage(text string) (string, error) {
	const columns = 74
	var lines []string
	for _, word := range strings.Fields(text) {
		if len(lines) == 0 || len(lines[len(lines)-1])+len(word)+1 > columns {
			lines = append(lines, word)
		} else {
			lines[len(lines)-1] += " " + word
		}
	}
	face := basicfont.Face7x13
	canvas := image.NewRGBA(image.Rect(0, 0, columns*face.Width+32, len(lines)*20+32))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	drawer := font.Drawer{Dst: canvas, Src: image.Black, Face: face}
	for i, line := range lines {
		drawer.Dot = fixed.P(16, 28+i*20)
		drawer.DrawString(line)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, canvas); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(encoded.Bytes()), nil
}

func fingerprintAnswer(format types.RelayFormat, body []byte) (string, error) {
	body = bytes.TrimSpace(body)
	if !bytes.HasPrefix(body, []byte("{")) {
		return fingerprintStreamAnswer(format, body)
	}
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
		if response.FailureType() == "" && response.StatusString() != "incomplete" {
			text.WriteString(relayconvert.ExtractAssistantTextFromResponses(&response))
		}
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
	if strings.TrimSpace(text.String()) == "" {
		return "", common.NewMessage("No fingerprint analysis available.")
	}
	return text.String(), nil
}

func fingerprintStreamAnswer(format types.RelayFormat, body []byte) (string, error) {
	var text strings.Builder
	complete := false
	for line := range bytes.SplitSeq(body, []byte{'\n'}) {
		data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		data = bytes.TrimSpace(data)
		if !ok || len(data) == 0 {
			continue
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			complete = complete || format == types.RelayFormatOpenAI
			continue
		}
		switch format {
		case types.RelayFormatOpenAI:
			var event dto.ChatCompletionsStreamResponse
			if err := common.Unmarshal(data, &event); err != nil {
				return "", err
			}
			if len(event.Choices) > 0 && event.Choices[0].Index == 0 {
				text.WriteString(event.Choices[0].Delta.GetContentString())
				complete = complete || event.IsFinished()
			}
		case types.RelayFormatOpenAIResponses:
			var event dto.ResponsesStreamResponse
			if err := common.Unmarshal(data, &event); err != nil {
				return "", err
			}
			if event.FailureType() != "" || event.Type == "response.incomplete" || event.Response.StatusString() == "incomplete" {
				return "", common.NewMessage("No fingerprint analysis available.")
			}
			if event.Type == "response.output_text.delta" {
				text.WriteString(event.Delta)
			}
			if event.IsTerminal() {
				complete = true
				if text.Len() == 0 && event.Response != nil {
					text.WriteString(relayconvert.ExtractAssistantTextFromResponses(event.Response))
				}
			}
		case types.RelayFormatClaude:
			var event dto.ClaudeResponse
			if err := common.Unmarshal(data, &event); err != nil {
				return "", err
			}
			if event.Delta != nil && event.Delta.Type == "text_delta" {
				text.WriteString(event.Delta.GetText())
			}
			complete = complete || event.Type == "message_stop"
		case types.RelayFormatGemini:
			var event dto.GeminiChatResponse
			if err := common.Unmarshal(data, &event); err != nil {
				return "", err
			}
			if len(event.Candidates) > 0 {
				for _, part := range event.Candidates[0].Content.Parts {
					if !part.Thought {
						text.WriteString(part.Text)
					}
				}
				complete = complete || event.Candidates[0].FinishReason != nil
			}
		default:
			return "", errFingerprintUnsupported
		}
	}
	if !complete || strings.TrimSpace(text.String()) == "" {
		return "", common.NewMessage("No fingerprint analysis available.")
	}
	return text.String(), nil
}
