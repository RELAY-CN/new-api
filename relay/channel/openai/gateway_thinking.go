package openai

import (
	"fmt"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// 只识别回答开头的推理块。正文开始后，代码和引用里的同名标签必须原样保留。
type thinkingPrefix struct {
	pending    string
	closing    string
	afterBlock bool
	done       bool
}

func (s *thinkingPrefix) split(text string, final bool) (answer, reasoning string) {
	if s.done {
		return text, ""
	}
	text = s.pending + text
	s.pending = ""
	var thoughts strings.Builder
	for {
		if s.closing == "" {
			if s.afterBlock {
				text = strings.TrimLeft(text, "\r\n")
			}
			start := strings.TrimLeft(text, " \t\r\n")
			switch {
			case strings.HasPrefix(start, "<thinking>"):
				text, s.closing = start[len("<thinking>"):], "</thinking>"
			case strings.HasPrefix(start, "<think>"):
				text, s.closing = start[len("<think>"):], "</think>"
			case !final && (strings.HasPrefix("<thinking>", start) || strings.HasPrefix("<think>", start)):
				// 连续空白可以直接下发，不随上游分片数量累积。
				s.pending = start
				return text[:len(text)-len(start)], thoughts.String()
			default:
				s.done = true
				return text, thoughts.String()
			}
		}
		before, after, found := strings.Cut(text, s.closing)
		if found {
			thoughts.WriteString(before)
			text, s.closing, s.afterBlock = after, "", true
			continue
		}
		// SSE 可在标签任意位置断开，只暂存可能属于结束标签的后缀。
		if i := strings.LastIndexByte(text, '<'); !final && i >= 0 && strings.HasPrefix(s.closing, text[i:]) {
			s.pending, text = strings.Clone(text[i:]), text[:i]
		}
		if thoughts.Len() == 0 {
			return "", text
		}
		thoughts.WriteString(text)
		return "", thoughts.String()
	}
}

// 同一个流里的不同 choice 或 Responses 文本块可以交错到达。
type gatewayThinking map[[2]int]*thinkingPrefix

func splitGatewayThinking(info *relaycommon.RelayInfo) bool {
	return info.GetChannelType() == constant.ChannelTypeSub2API && !info.ChannelSetting.ThinkingToContent
}

func newGatewayThinking(info *relaycommon.RelayInfo) gatewayThinking {
	if !splitGatewayThinking(info) {
		return nil
	}
	return make(gatewayThinking)
}

func (g gatewayThinking) prefix(index, part int) *thinkingPrefix {
	key := [2]int{index, part}
	if g[key] == nil {
		g[key] = &thinkingPrefix{}
	}
	return g[key]
}

func (g gatewayThinking) chat(data string, stream, final bool) (string, error) {
	field := "message"
	if stream {
		field = "delta"
	}
	for i, choice := range ojson.Get(data, "choices").All() {
		msg := choice.Get(field)
		content := msg.Get("content")
		index := int(i.Int())
		if id := choice.Get("index"); id.Exists() {
			index = int(id.Int())
		}
		state := g.prefix(index, 0)
		if state.done || (content.Type != ojson.String && state.pending == "") {
			continue
		}
		answer, reasoning := state.split(content.Str, final || choice.Get("finish_reason").Str != "")
		if answer == content.Str && reasoning == "" {
			continue
		}
		path := fmt.Sprintf("choices.%d.%s.", i.Int(), field)
		var err error
		data, err = ojson.Set(data, path+"content", answer)
		if err != nil {
			return "", err
		}
		if reasoning != "" && msg.Get("reasoning_content").Str == "" && msg.Get("reasoning").Str == "" {
			data, err = ojson.Set(data, path+"reasoning_content", reasoning)
			if err != nil {
				return "", err
			}
		}
	}
	return data, nil
}

// Responses 的增量、结束事件和完整快照都可能含同一段正文。保留原生推理项及输出索引。
func (g gatewayThinking) responses(data string, event *dto.ResponsesStreamResponse) (string, error) {
	switch event.Type {
	case "response.output_text.delta":
		var output, part int
		if event.OutputIndex != nil {
			output = *event.OutputIndex
		}
		if event.ContentIndex != nil {
			part = *event.ContentIndex
		}
		answer, _ := g.prefix(output, part).split(event.Delta, false)
		if answer != event.Delta {
			return ojson.Set(data, "delta", answer)
		}
	case "response.output_text.done":
		if event.Text != nil {
			return cleanOutputText(data, "text", *event.Text)
		}
	case "response.content_part.added", "response.content_part.done":
		if event.Part != nil && event.Part.Type == "output_text" {
			return cleanOutputText(data, "part.text", event.Part.Text)
		}
	}
	if event.Item != nil {
		return cleanOutputMessage(data, "item", event.Item)
	}
	if event.Response != nil {
		return cleanOutputMessages(data, "response.output", event.Response.Output)
	}
	return data, nil
}

func cleanOutputMessages(data, path string, output []dto.ResponsesOutput) (string, error) {
	for i := range output {
		var err error
		data, err = cleanOutputMessage(data, fmt.Sprintf("%s.%d", path, i), &output[i])
		if err != nil {
			return "", err
		}
	}
	return data, nil
}

func cleanOutputMessage(data, path string, item *dto.ResponsesOutput) (string, error) {
	if item.Type != "message" || (item.Role != "" && item.Role != "assistant") {
		return data, nil
	}
	for i, part := range item.Content {
		if part.Type == "output_text" {
			var err error
			data, err = cleanOutputText(data, fmt.Sprintf("%s.content.%d.text", path, i), part.Text)
			if err != nil {
				return "", err
			}
		}
	}
	return data, nil
}

func cleanOutputText(data, path, text string) (string, error) {
	answer, _ := (&thinkingPrefix{}).split(text, true)
	if answer == text {
		return data, nil
	}
	return ojson.Set(data, path, answer)
}
