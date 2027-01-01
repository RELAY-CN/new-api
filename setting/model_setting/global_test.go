package model_setting

import (
	"bytes"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDownstreamClientPolicy(t *testing.T) {
	assert.True(t, defaultOpenaiSettings.DownstreamClientPolicy.Enabled)
	settings := GetGlobalSettings()
	previous := settings.DownstreamClientPolicy
	t.Cleanup(func() { settings.DownstreamClientPolicy = previous })
	load := func(raw string) {
		t.Helper()
		require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"downstream_client_policy": raw}))
	}
	load(`{"enabled":true,"allow":[{"originator":" CLI ","ua_contains":["CODE","/1"]}],"deny":[{"originator":"bad","ua_contains":["blocked","legacy"]}]}`)
	assert.True(t, AllowsDownstreamClient("cli", "Code/1.0"))
	assert.False(t, AllowsDownstreamClient("cli", "Code/2.0"))
	assert.False(t, AllowsDownstreamClient("cli-extra", "Code/1.0"))
	assert.False(t, AllowsDownstreamClient("cli", "Code/1.0 LEGACY"))
	assert.False(t, AllowsDownstreamClient("", "Code/1.0"))
	load(`{"enabled":true,"deny":[{"originator":"bad","ua_contains":["bot"]}]}`)
	assert.False(t, AllowsDownstreamClient(" BAD ", "other"))
	assert.False(t, AllowsDownstreamClient("", "Robot"))
	assert.True(t, AllowsDownstreamClient("", "other"), "removed allow rules must not survive a reload")
	load(`{"enabled":true,"allow":[{"ua_contains":["zcode/"]}]}`)
	assert.True(t, AllowsDownstreamClient("", "ZCode/3.17.1"))
	assert.False(t, AllowsDownstreamClient("", "opencode/2.4.2"))
	load(`{"enabled":true,"allow":[{"originator":"cli"}],"deny":[{"ua_contains":["magpie/"]}]}`)
	assert.True(t, AllowsDownstreamClient("cli", "other"))
	assert.False(t, AllowsDownstreamClient("cli", "Magpie/1.0"))
	load(`{"enabled":true,"allow":[{"originator":"codex_cli_rs","ua_contains":["codex_cli_rs/"]}],"deny":[{"ua_contains":["blocked"]}]}`)
	assert.True(t, AllowsDownstreamClient("codex_cli_rs", "codex_cli_rs/0.177.3"))
	assert.True(t, AllowsDownstreamClient("codex-tui", "codex-tui/0.180.0 (Windows)"))
	assert.False(t, AllowsDownstreamClient("codex-tui", "codex-tui/0.180.0 blocked"))
	assert.False(t, AllowsDownstreamClient("codex-tui", "codex_cli_rs/0.177.3"))
	assert.False(t, AllowsDownstreamClient("codex_cli_rs", "codex-tui/0.180.0"))
	assert.False(t, AllowsDownstreamClient("", "codex-tui/0.180.0"))
	assert.False(t, AllowsDownstreamClient("codex-tui", "Magpie/0.1.8170"))
	assert.False(t, AllowsDownstreamClient("", "Magpie/0.1.8170"))
	load(`{"enabled":true,"allow":[{"originator":"codex_cli_rs","ua_contains":["codex_cli_rs/","windows"]}]}`)
	assert.False(t, AllowsDownstreamClient("codex-tui", "codex-tui/0.180.0 (Windows)"), "custom restrictions are exact")
	load(`{"enabled":true,"deny":[{"originator":"codex_cli_rs","ua_contains":["codex_cli_rs/"]}]}`)
	assert.False(t, AllowsDownstreamClient("codex-tui", "other"))
	assert.False(t, AllowsDownstreamClient("", "codex-tui/0.180.0"))
	assert.True(t, AllowsDownstreamClient("", "Magpie/0.1.8170"))
	load(`{"enabled":true}`)
	assert.True(t, AllowsDownstreamClient("", "any client"), "enabled empty policy has no selected client rules")
	load(`{"enabled":false}`)
	assert.True(t, AllowsDownstreamClient("bad", "bot"))
	for _, raw := range []string{
		`null`, `{}`, `{"enabled":true,"allow":[{}]}`, `{"enabled":true,"deny":[{}]}`,
		`{"enabled":true,"deny":[{"ua_contains":[" "]}]}`, `{"enabled":true,"deny":[{"originator":"cli","ua_contain":["bot"]}]}`,
	} {
		var policy DownstreamClientPolicy
		assert.Error(t, common.UnmarshalJsonStr(raw, &policy), raw)
	}
	load(`{"enabled":true,"allow":[{}]}`)
	assert.False(t, AllowsDownstreamClient("cli", "other"), "malformed policy must fail closed")
	configValues, err := config.ConfigToMap(settings)
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":true,"allow":[{}]}`, configValues["downstream_client_policy"])
}

func TestShouldPreserveThinkingSuffixExactAndRegex(t *testing.T) {
	settings := GetGlobalSettings()
	original := append([]string(nil), settings.ThinkingModelBlacklist...)
	t.Cleanup(func() { settings.ThinkingModelBlacklist = original })

	assert.True(t, ShouldPreserveThinkingSuffix("kimi-k2-thinking"))
	assert.True(t, ShouldPreserveThinkingSuffix("moonshotai/kimi-k2-thinking"))
	assert.False(t, ShouldPreserveThinkingSuffix("m@sha256:abc"))

	settings.ThinkingModelBlacklist = []string{
		"kimi-k2-thinking",
		"re:[",
		"re:",
		"re:.*@sha256:.*",
	}

	var logged bytes.Buffer
	previous := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logged
	t.Cleanup(func() { gin.DefaultErrorWriter = previous })

	assert.True(t, ShouldPreserveThinkingSuffix("kimi-k2-thinking"))
	assert.True(t, ShouldPreserveThinkingSuffix("m@sha256:abc"))
	assert.False(t, ShouldPreserveThinkingSuffix("m@sha256"))
	assert.False(t, ShouldPreserveThinkingSuffix("qwen3-max@thinking:on"))
	require.Contains(t, logged.String(), `invalid thinking_model_blacklist regex "re:["`)
	require.Contains(t, logged.String(), `invalid thinking_model_blacklist regex "re:"`)

	settings.ThinkingModelBlacklist = []string{"re:^beta@"}
	assert.False(t, ShouldPreserveThinkingSuffix("m@sha256:abc"))
	assert.True(t, ShouldPreserveThinkingSuffix("beta@sha256:abc"))
	assert.False(t, ShouldPreserveThinkingSuffix("alpha@sha256:abc"))
}
