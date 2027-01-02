package oairesponses

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

const (
	responsesEventCreated                   = "response.created"
	responsesEventCompleted                 = "response.completed"
	responsesEventDone                      = "response.done"
	responsesEventIncomplete                = "response.incomplete"
	responsesEventOutputTextDelta           = "response.output_text.delta"
	responsesEventRefusalDelta              = "response.refusal.delta"
	responsesEventRefusalDone               = "response.refusal.done"
	responsesEventOutputTextAnnotationAdded = "response.output_text.annotation.added"
	responsesEventOutputItemAdded           = "response.output_item.added"
	responsesEventOutputItemDone            = "response.output_item.done"
	responsesEventFunctionArgsDelta         = "response.function_call_arguments.delta"
	responsesEventFunctionArgsDone          = "response.function_call_arguments.done"
	responsesEventCustomToolInputDelta      = "response.custom_tool_call_input.delta"
	responsesEventCustomToolInputDone       = "response.custom_tool_call_input.done"
	responsesEventReasoningSummaryDelta     = "response.reasoning_summary_text.delta"
	responsesEventReasoningSummaryDone      = "response.reasoning_summary_text.done"
	responsesEventReasoningTextDelta        = "response.reasoning_text.delta"
	responsesEventReasoningTextDone         = "response.reasoning_text.done"
	responsesOutputTypeFunctionCall         = "function_call"
	responsesOutputTypeCustomToolCall       = "custom_tool_call"
	responsesOutputTypeMessage              = "message"
	responsesOutputTypeReasoning            = "reasoning"
	responsesIncompleteReasonContentFilter  = "content_filter"
	responsesIncompleteReasonMaxTokens      = "max_output_tokens"
)

func ResponsesFinishReasonFromStatus(resp *dto.OpenAIResponsesResponse) (string, bool) {
	if resp == nil {
		return "", false
	}

	status := resp.StatusString()
	if status != "incomplete" {
		return "", false
	}

	reason := ""
	if resp.IncompleteDetails != nil {
		reason = strings.TrimSpace(resp.IncompleteDetails.Reason)
	}
	if reason == responsesIncompleteReasonContentFilter {
		return "content_filter", true
	}
	return "length", true
}

func ResponsesResponseToChatCompletionsResponse(resp *dto.OpenAIResponsesResponse, id string) (*dto.OpenAITextResponse, *dto.Usage, error) {
	if resp == nil {
		return nil, nil, errors.New("response is nil")
	}

	var refusal strings.Builder
	text := extractOutputText(resp, false, &refusal)
	reasoning := ExtractReasoningTextFromResponses(resp)

	usage := UsageFromResponsesUsage(resp.Usage)

	created := int64(resp.CreatedAt)

	var toolCalls []dto.ToolCallResponse
	if len(resp.Output) > 0 {
		for _, out := range resp.Output {
			if !isResponsesToolOutputType(out.Type) {
				continue
			}
			name := strings.TrimSpace(out.Name)
			if name == "" {
				continue
			}
			callId := responsesToolCallID(out.CallId, out.ID)
			if out.Type == responsesOutputTypeCustomToolCall {
				toolCalls = append(toolCalls, dto.ToolCallResponse{
					ID:   callId,
					Type: dto.CustomType,
					Custom: &dto.CustomToolCallResponse{
						Name:  name,
						Input: out.InputString(),
					},
				})
				continue
			}
			toolCalls = append(toolCalls, dto.ToolCallResponse{
				ID:   callId,
				Type: "function",
				Function: dto.FunctionResponse{
					Name:      name,
					Arguments: out.ArgumentsString(),
				},
			})
		}
	}

	finishReason := "stop"
	if mappedReason, ok := ResponsesFinishReasonFromStatus(resp); ok {
		finishReason = mappedReason
	} else if len(toolCalls) > 0 {
		finishReason = "tool_calls"
	}

	msg := dto.Message{
		Role:    "assistant",
		Content: text,
	}
	if refusal.Len() > 0 {
		msg.Refusal = kitutil.GetPointer(refusal.String())
	}
	if annotations, err := responsesAnnotationsToChat(resp); err != nil {
		return nil, nil, err
	} else if len(annotations) > 0 {
		msg.Annotations = annotations
	}
	if reasoning != "" {
		msg.ReasoningContent = &reasoning
	}
	if len(toolCalls) > 0 {
		msg.SetToolCalls(toolCalls)
	}

	out := &dto.OpenAITextResponse{
		Id:      id,
		Object:  "chat.completion",
		Created: created,
		Model:   resp.Model,
		Choices: []dto.OpenAITextResponseChoice{
			{
				Index:        0,
				Message:      msg,
				FinishReason: finishReason,
			},
		},
		Usage: *usage,
	}

	return out, usage, nil
}

func responsesAnnotationsToChat(resp *dto.OpenAIResponsesResponse) ([]byte, error) {
	annotations := make([]any, 0)
	for _, output := range resp.Output {
		if output.Type != responsesOutputTypeMessage {
			continue
		}
		for _, content := range output.Content {
			for _, annotation := range content.Annotations {
				converted, err := responseAnnotationToChat(annotation)
				if err != nil {
					return nil, err
				}
				annotations = append(annotations, converted)
			}
		}
	}
	if len(annotations) == 0 {
		return nil, nil
	}
	return kitutil.Marshal(annotations)
}

func responseAnnotationToChat(annotation any) (map[string]any, error) {
	value, ok := annotation.(map[string]any)
	if !ok {
		converted, err := kitutil.Any2Type[map[string]any](annotation)
		if err != nil {
			return nil, fmt.Errorf("invalid Responses annotation: %w", err)
		}
		value = converted
	}
	if strings.TrimSpace(kitutil.Interface2String(value["type"])) != "url_citation" {
		return value, nil
	}
	citation := make(map[string]any, len(value)-1)
	for key, item := range value {
		if key != "type" {
			citation[key] = item
		}
	}
	return map[string]any{
		"type":         "url_citation",
		"url_citation": citation,
	}, nil
}

func UsageFromResponsesUsage(src *dto.Usage) *dto.Usage {
	return usageFromResponsesUsage(src, true)
}

// NormalizeResponsesUsage maps Responses usage into the shared accounting
// shape without creating a BillingUsage snapshot. Native Responses handlers
// use it so passthrough traffic preserves an existing snapshot but does not
// introduce a conversion sidecar solely for local settlement.
func NormalizeResponsesUsage(src *dto.Usage) *dto.Usage {
	return usageFromResponsesUsage(src, false)
}

func usageFromResponsesUsage(src *dto.Usage, createBillingSnapshot bool) *dto.Usage {
	usage := &dto.Usage{}
	if src == nil {
		return usage
	}
	usage.UsageSemantic = src.UsageSemantic
	usage.UsageSource = src.UsageSource
	usage.BillingUsage = dto.CloneBillingUsage(src.BillingUsage)
	if usage.BillingUsage == nil && createBillingSnapshot {
		usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(src)
	}
	usage.Cost = src.Cost
	if src.InputTokens != 0 {
		usage.PromptTokens = src.InputTokens
		usage.InputTokens = src.InputTokens
	}
	if src.OutputTokens != 0 {
		usage.CompletionTokens = src.OutputTokens
		usage.OutputTokens = src.OutputTokens
	}
	if src.TotalTokens != 0 {
		usage.TotalTokens = src.TotalTokens
	} else {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if src.InputTokensDetails != nil {
		usage.PromptTokensDetails = src.InputTokensDetails.Clone()
	}
	if src.CompletionTokenDetails.ReasoningTokens != 0 ||
		src.CompletionTokenDetails.TextTokens != 0 ||
		src.CompletionTokenDetails.AudioTokens != 0 ||
		src.CompletionTokenDetails.ImageTokens != 0 {
		usage.CompletionTokenDetails.ReasoningTokens = src.CompletionTokenDetails.ReasoningTokens
		usage.CompletionTokenDetails.TextTokens = src.CompletionTokenDetails.TextTokens
		usage.CompletionTokenDetails.AudioTokens = src.CompletionTokenDetails.AudioTokens
		usage.CompletionTokenDetails.ImageTokens = src.CompletionTokenDetails.ImageTokens
	}
	usage.ClaudeCacheCreation5mTokens = src.ClaudeCacheCreation5mTokens
	usage.ClaudeCacheCreation1hTokens = src.ClaudeCacheCreation1hTokens
	return usage
}

// ExtractAssistantTextFromResponses excludes reasoning, which can have its own deltas.
func ExtractAssistantTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	return extractOutputText(resp, false, nil)
}

// ExtractOutputTextFromResponses keeps the full fallback for callers that
// estimate usage when the upstream omits it.
func ExtractOutputTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	// 用量估算仍需统计只有推理、尚未生成可见回答的响应。
	return extractOutputText(resp, true, nil)
}

func extractOutputText(resp *dto.OpenAIResponsesResponse, includeReasoning bool, refusal *strings.Builder) string {
	if resp == nil || len(resp.Output) == 0 {
		return ""
	}

	var sb strings.Builder

	// Prefer assistant message outputs.
	for _, out := range resp.Output {
		if out.Type != responsesOutputTypeMessage {
			continue
		}
		if out.Role != "" && out.Role != "assistant" {
			continue
		}
		var outputText strings.Builder
		for _, c := range out.Content {
			switch c.Type {
			case "output_text":
				outputText.WriteString(c.Text)
			case dto.ContentTypeRefusal:
				// Chat 单独返回拒答，估算用量时按原顺序合并到回答中。
				if refusal != nil {
					refusal.WriteString(c.Refusal)
				} else {
					outputText.WriteString(c.Refusal)
				}
			}
		}
		appendSeparatedText(&sb, outputText.String())
	}
	if sb.Len() > 0 || refusal != nil && refusal.Len() > 0 {
		return sb.String()
	}
	for _, out := range resp.Output {
		if out.Type == responsesOutputTypeReasoning {
			if includeReasoning {
				// Empty terminal streams are reconstructed as summaries. Prefer
				// reasoning content when both forms describe the same output.
				appendSeparatedText(&sb, reasoningOutputText(&out))
			}
			continue
		}
		var outputText strings.Builder
		for _, c := range out.Content {
			if !includeReasoning && c.Type == "reasoning_text" {
				continue
			}
			if c.Text != "" {
				outputText.WriteString(c.Text)
			}
		}
		appendSeparatedText(&sb, outputText.String())
	}
	return sb.String()
}

func ExtractReasoningTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	if resp == nil || len(resp.Output) == 0 {
		return ""
	}

	var sb strings.Builder
	for _, out := range resp.Output {
		if out.Type != responsesOutputTypeReasoning {
			continue
		}
		appendSeparatedText(&sb, reasoningOutputText(&out))
	}
	return sb.String()
}

func reasoningOutputText(output *dto.ResponsesOutput) string {
	if output == nil {
		return ""
	}
	var text strings.Builder
	hasContentText := false
	for _, part := range output.Content {
		if part.Text != "" {
			hasContentText = true
			break
		}
	}
	if hasContentText {
		for _, part := range output.Content {
			appendSeparatedText(&text, part.Text)
		}
		return text.String()
	}
	for _, part := range output.Summary {
		appendSeparatedText(&text, part.Text)
	}
	return text.String()
}

func appendSeparatedText(builder *strings.Builder, text string) {
	if builder == nil || text == "" {
		return
	}
	if builder.Len() > 0 {
		builder.WriteString(responsesParagraphSeparator(trailingNewlines(builder.String()), text))
	}
	builder.WriteString(text)
}

func trailingNewlines(text string) int {
	if strings.HasSuffix(text, "\n\n") {
		return 2
	}
	if strings.HasSuffix(text, "\n") {
		return 1
	}
	return 0
}

func responsesParagraphSeparator(trailing int, text string) string {
	missing := 2 - trailing
	for i := 0; i < len(text) && missing > 0 && text[i] == '\n'; i++ {
		missing--
	}
	return "\n\n"[:missing]
}

type responsesReasoningPart struct {
	index *int
	start int
	done  bool
}

func (p *responsesReasoningPart) advance(index *int) bool {
	// 缺少段索引的兼容上游仍使用 done 标记段边界。
	newPart := p.done
	if p.index != nil && index != nil {
		newPart = *p.index != *index
	}
	if index != nil || newPart {
		p.index = index
	}
	p.done = false
	return newPart
}

func (p *responsesReasoningPart) delta(event *dto.ResponsesStreamResponse, current string) string {
	index := cmp.Or(event.SummaryIndex, event.ContentIndex)
	delta := event.Delta
	done := event.Type == responsesEventReasoningSummaryDone || event.Type == responsesEventReasoningTextDone
	if done {
		if event.Text == nil || *event.Text == "" {
			p.done = current != ""
			return ""
		}
		delta = *event.Text
		if p.index == nil || index == nil || *p.index == *index {
			// 快照只覆盖当前段，已输出的前缀和段间换行不能重复发送。
			p.done = true
			tail, ok := strings.CutPrefix(delta, current[p.start:])
			if !ok {
				return ""
			}
			if index != nil {
				p.index = index
			}
			return tail
		}
	}
	if delta == "" {
		return ""
	}
	if p.advance(index) && current != "" {
		separator := responsesParagraphSeparator(trailingNewlines(current), delta)
		p.start = len(current) + len(separator)
		delta = separator + delta
	}
	p.done = done
	return delta
}

func ensureIncompleteResponse(resp *dto.OpenAIResponsesResponse) *dto.OpenAIResponsesResponse {
	if resp == nil {
		resp = &dto.OpenAIResponsesResponse{}
	}
	resp.MarkIncomplete()
	return resp
}

func responsesToolCallID(callID, itemID string) string {
	return cmp.Or(strings.TrimSpace(callID), strings.TrimSpace(itemID))
}

func isResponsesToolOutputType(outputType string) bool {
	return outputType == responsesOutputTypeFunctionCall || outputType == responsesOutputTypeCustomToolCall
}

func responseStreamEventItemID(event *dto.ResponsesStreamResponse) string {
	if event == nil {
		return ""
	}
	if event.Item != nil {
		if itemID := strings.TrimSpace(event.Item.ID); itemID != "" {
			return itemID
		}
	}
	return strings.TrimSpace(event.ItemID)
}

func fallbackToolKey(itemID string, callID string, outputIndex *int) string {
	if outputIndex != nil {
		return fmt.Sprintf("output:%d", *outputIndex)
	}
	if strings.TrimSpace(itemID) != "" {
		return "item:" + strings.TrimSpace(itemID)
	}
	if strings.TrimSpace(callID) != "" {
		return "call:" + strings.TrimSpace(callID)
	}
	return ""
}

func fallbackCallID(event *dto.ResponsesStreamResponse) string {
	if event == nil {
		return ""
	}
	if strings.TrimSpace(event.ItemID) != "" {
		return strings.TrimSpace(event.ItemID)
	}
	if event.OutputIndex != nil {
		return fmt.Sprintf("call_output_%d", *event.OutputIndex)
	}
	return ""
}
