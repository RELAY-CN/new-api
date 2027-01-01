package model_setting

import (
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/config"
)

type ChatCompletionsToResponsesPolicy struct {
	Enabled       bool     `json:"enabled"`
	AllChannels   bool     `json:"all_channels"`
	ChannelIDs    []int    `json:"channel_ids,omitempty"`
	ChannelTypes  []int    `json:"channel_types,omitempty"`
	ModelPatterns []string `json:"model_patterns,omitempty"`
}

func (p ChatCompletionsToResponsesPolicy) IsChannelEnabled(channelID int, channelType int) bool {
	if !p.Enabled {
		return false
	}
	if p.AllChannels {
		return true
	}

	if channelID > 0 && len(p.ChannelIDs) > 0 && slices.Contains(p.ChannelIDs, channelID) {
		return true
	}
	if channelType > 0 && len(p.ChannelTypes) > 0 && slices.Contains(p.ChannelTypes, channelType) {
		return true
	}
	return false
}

type GlobalSettings struct {
	PassThroughRequestEnabled bool     `json:"pass_through_request_enabled"`
	ThinkingModelBlacklist    []string `json:"thinking_model_blacklist"`
	// EffortTailModelIDs lists real model IDs that sit inside the GPT/o-series
	// family whitelist but whose names already end in an effort word.
	EffortTailModelIDs               []string                         `json:"effort_tail_model_ids"`
	ChatCompletionsToResponsesPolicy ChatCompletionsToResponsesPolicy `json:"chat_completions_to_responses_policy"`
	AnthropicToOpenAIEnabled         bool                             `json:"anthropic_to_openai_enabled"`
	GeminiToOpenAIEnabled            bool                             `json:"gemini_to_openai_enabled"`
	DownstreamClientPolicy           DownstreamClientPolicy           `json:"downstream_client_policy"`
}

// 默认配置
var defaultOpenaiSettings = GlobalSettings{
	PassThroughRequestEnabled: false,
	ThinkingModelBlacklist: []string{
		"moonshotai/kimi-k2-thinking",
		"kimi-k2-thinking",
	},
	EffortTailModelIDs: []string{
		"gpt-5.1-codex-max",
		"qwen-image-edit-max",
		"qwen-max",
		"stable-diffusion-3-medium",
		"yi-medium",
	},
	ChatCompletionsToResponsesPolicy: ChatCompletionsToResponsesPolicy{
		Enabled:     false,
		AllChannels: true,
	},
	DownstreamClientPolicy: DownstreamClientPolicy{Enabled: true, valid: true},
}

// 全局实例
var globalSettings = defaultOpenaiSettings

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("global", &globalSettings)
}

func GetGlobalSettings() *GlobalSettings {
	return &globalSettings
}

const (
	anthropicSuffix = "-cc"
	geminiSuffix    = "-gg"
)

// OpenAICompatibilitySuffix 只在对应的入站协议启用，透传请求不能重写模型名。
func OpenAICompatibilitySuffix(protocol int) string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	if globalSettings.PassThroughRequestEnabled {
		return ""
	}
	switch {
	case protocol == constant.ChannelTypeAnthropic && globalSettings.AnthropicToOpenAIEnabled:
		return anthropicSuffix
	case protocol == constant.ChannelTypeGemini && globalSettings.GeminiToOpenAIEnabled:
		return geminiSuffix
	}
	return ""
}

// CanAliasOpenAIModel 保证模型发现和请求解析都不叠加协议后缀。
func CanAliasOpenAIModel(name string) bool {
	return name != "" && !strings.HasSuffix(name, anthropicSuffix) && !strings.HasSuffix(name, geminiSuffix) &&
		!common.IsImageGenerationModel(name)
}

const thinkingBlacklistRegexPrefix = "re:"

type thinkingBlacklistCompiled struct {
	source  string
	exact   []string
	regexes []*regexp.Regexp
}

var (
	thinkingBlacklistMu     sync.RWMutex
	thinkingBlacklistSource []string
	thinkingBlacklistRules  []string
)

// Check and log malformed rules once per configuration change.
func thinkingBlacklist() []string {
	entries := globalSettings.ThinkingModelBlacklist
	thinkingBlacklistMu.RLock()
	if slices.Equal(entries, thinkingBlacklistSource) {
		rules := thinkingBlacklistRules
		thinkingBlacklistMu.RUnlock()
		return rules
	}
	thinkingBlacklistMu.RUnlock()

	thinkingBlacklistMu.Lock()
	defer thinkingBlacklistMu.Unlock()
	if slices.Equal(entries, thinkingBlacklistSource) {
		return thinkingBlacklistRules
	}
	rules := make([]string, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if err := match.ValidateModelRule(entry); err != nil {
			if err == match.ErrEmptyRegex {
				common.SysError(common.LogText("invalid thinking_model_blacklist regex %q: pattern is empty", entry))
			} else {
				common.SysError(common.LogText("invalid thinking_model_blacklist regex %q: %v", entry, err))
			}
			continue
		}
		rules = append(rules, entry)
	}
	thinkingBlacklistSource = slices.Clone(entries)
	thinkingBlacklistRules = rules
	return rules
}

// ShouldPreserveThinkingSuffix reports whether the full model name is exempt
// from host thinking-suffix and @-modifier parsing. Exact blacklist entries
// match the complete name; entries prefixed with re: are Go regular expressions
// matched with MatchString against the same full name.
func ShouldPreserveThinkingSuffix(modelName string) bool {
	target := strings.TrimSpace(modelName)
	return target != "" && match.ModelRule.Any(target, thinkingBlacklist())
}

// ShouldPreserveEffortTail reports whether modelName is a real model ID whose
// name already ends in an effort word. Entries match the complete name and the
// de-namespaced bare name.
func ShouldPreserveEffortTail(modelName string) bool {
	target := strings.TrimSpace(modelName)
	if target == "" {
		return false
	}
	bare := target
	if slash := strings.LastIndex(target, "/"); slash >= 0 {
		bare = target[slash+1:]
	}

	for _, entry := range globalSettings.EffortTailModelIDs {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == target || entry == bare {
			return true
		}
	}
	return false
}
