package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
)

// GetAdvancedCustomPreset returns fresh defaults.
func GetAdvancedCustomPreset(channelType int) *dto.AdvancedCustomConfig {
	bearerAuth := &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "Authorization", Value: "Bearer {api_key}"}
	switch channelType {
	case constant.ChannelTypeVLLM, constant.ChannelTypeSGLang:
		config := &dto.AdvancedCustomConfig{}
		for _, path := range []string{"/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/embeddings", "/v1/messages", dto.AdvancedCustomModelListPath} {
			config.Routes = append(config.Routes, dto.AdvancedCustomRoute{
				IncomingPath: path, UpstreamPath: path, Converter: relayconvert.ConverterNone, Auth: bearerAuth,
			})
		}
		if channelType == constant.ChannelTypeSGLang {
			for _, path := range []string{"/v1/rerank", "/rerank"} {
				config.Routes = append(config.Routes, dto.AdvancedCustomRoute{
					IncomingPath: path, UpstreamPath: "/v1/rerank", Converter: dto.AdvancedCustomConverterSGLangRerank,
				})
			}
		}
		return config
	case constant.ChannelTypeOpenAIToAnthropic:
		// OpenAI-format clients reach an Anthropic Messages upstream; native
		// Messages requests pass through. Anthropic headers are added by the
		// adaptor for Claude-bound routes.
		auth := &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-api-key", Value: "{api_key}"}
		return &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{
			{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/messages", Converter: relayconvert.ConverterOpenAIChatToClaudeMessages, Auth: auth},
			{IncomingPath: "/v1/responses", UpstreamPath: "/v1/messages", Converter: relayconvert.ConverterOpenAIResponsesToClaudeMessages, Auth: auth},
			{IncomingPath: "/v1/messages", UpstreamPath: "/v1/messages", Converter: relayconvert.ConverterNone, Auth: auth},
			{IncomingPath: dto.AdvancedCustomModelListPath, UpstreamPath: dto.AdvancedCustomModelListPath, Converter: relayconvert.ConverterNone, Auth: auth},
		}}
	case constant.ChannelTypeAnthropicToOpenAI:
		// Anthropic Messages clients reach an OpenAI-compatible upstream through
		// Chat Completions, which nearly every compatible provider serves; OpenAI
		// requests pass through.
		return &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{
			{IncomingPath: "/v1/messages", UpstreamPath: "/v1/chat/completions", Converter: relayconvert.ConverterClaudeMessagesToOpenAIChat, Auth: bearerAuth},
			{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions", Converter: relayconvert.ConverterNone, Auth: bearerAuth},
			{IncomingPath: "/v1/responses", UpstreamPath: "/v1/responses", Converter: relayconvert.ConverterNone, Auth: bearerAuth},
			{IncomingPath: "/v1/embeddings", UpstreamPath: "/v1/embeddings", Converter: relayconvert.ConverterNone, Auth: bearerAuth},
			{IncomingPath: dto.AdvancedCustomModelListPath, UpstreamPath: dto.AdvancedCustomModelListPath, Converter: relayconvert.ConverterNone, Auth: bearerAuth},
		}}
	default:
		return nil
	}
}
