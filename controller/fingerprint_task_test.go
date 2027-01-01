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
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFingerprintSampleUsesTheChannelAdapterAndModelMapping(t *testing.T) {
	userID := setupChannelCreateTest(t)
	service.InitHttpClient()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		var request dto.GeneralOpenAIRequest
		if !assert.NoError(t, common.DecodeJson(r.Body, &request)) || !assert.Len(t, request.Messages, 1) {
			return
		}
		assert.Equal(t, "mapped-model", request.Model)
		assert.Equal(t, "sample prompt", request.Messages[0].StringContent())
		assert.Greater(t, request.GetMaxTokens(), uint(300))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"1 2 3"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`))
	}))
	defer upstream.Close()
	mapping := `{"gpt-4o-mini":"mapped-model"}`
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), BaseURL: &upstream.URL, Key: t.Name(),
		Models: "gpt-4o-mini", ModelMapping: &mapping, Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, channel.Insert())
	result := testChannelWithPrompt(t.Context(), channel, userID, "", "", false, channelTestPrompt{user: "sample prompt", fingerprint: true})
	require.NoError(t, result.localErr)
	assert.Equal(t, "1 2 3", result.answer)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/?fingerprint=true&endpoint_type=embeddings", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
	c.Set("id", userID)
	TestChannel(c)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
	assert.Equal(t, errFingerprintUnsupported.Error(), response.Message)
}

func TestFingerprintAnswerIgnoresReasoningAndOtherCandidates(t *testing.T) {
	for _, tc := range []struct {
		format types.RelayFormat
		body   string
	}{
		{types.RelayFormatOpenAI, `{"choices":[{"message":{"reasoning_content":"99","content":"1 2"}},{"message":{"content":"3"}}]}`},
		{types.RelayFormatOpenAIResponses, `{"output":[{"type":"reasoning","summary":[{"text":"99"}]},{"type":"message","content":[{"type":"output_text","text":"1 2"}]}]}`},
		{types.RelayFormatClaude, `{"content":[{"type":"thinking","text":"99"},{"type":"text","text":"1 "},{"type":"text","text":"2"}]}`},
		{types.RelayFormatGemini, `{"candidates":[{"content":{"parts":[{"thought":true,"text":"99"},{"text":"1 2"}]}}]}`},
	} {
		answer, err := fingerprintAnswer(tc.format, []byte(tc.body))
		require.NoError(t, err)
		assert.Equal(t, "1 2", answer)
	}
	_, err := fingerprintAnswer(types.RelayFormatOpenAIResponses, []byte(`{"output":[{"type":"reasoning","summary":[{"text":"99"}]}]}`))
	require.Error(t, err)
	_, err = fingerprintAnswer(types.RelayFormatOpenAI, []byte(`{`))
	require.Error(t, err)
}

func TestFingerprintScheduleIndependentOfHealthChecks(t *testing.T) {
	t.Setenv("CHANNEL_TEST_FREQUENCY", "")
	t.Setenv("CHANNEL_TEST_ENABLED", "false")
	settings := operation_setting.GetMonitorSetting()
	original := *settings
	t.Cleanup(func() { *settings = original })
	settings.AutoTestFingerprintEnabled = true
	settings.AutoTestChannelMinutes = 7
	assert.True(t, fingerprintTestHandler{}.Enabled())
	assert.False(t, channelTestHandler{}.Enabled())
	assert.Equal(t, channelTestHandler{}.Interval(), fingerprintTestHandler{}.Interval())
}

func TestSelectFingerprintTargetsDeduplicatesSharedChannelsAndPrefersExactGroups(t *testing.T) {
	high := int64(10)
	abilities := []model.AbilityWithChannel{
		{Ability: model.Ability{Group: "all", Model: "model-a", ChannelId: 1, Priority: &high, Enabled: true}},
		{Ability: model.Ability{Group: "default", Model: "model-a", ChannelId: 2, Enabled: true}},
		{Ability: model.Ability{Group: "internal", Model: "model-a", ChannelId: 3, Enabled: true}},
		{Ability: model.Ability{Group: "default", Model: "model-b", ChannelId: 1, Enabled: true}},
		{Ability: model.Ability{Group: "default", Model: "model-b", ChannelId: 2, Priority: &high, Enabled: true}},
	}
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusAutoDisabled},
	}
	targets := selectFingerprintTargets(abilities, channels, []string{"auto", "default", "internal"})
	require.Len(t, targets, 2)
	assert.ElementsMatch(t, []string{"auto", "internal"}, targets[1]["model-a"])
	assert.NotContains(t, targets[1], "model-b")
	assert.Equal(t, []string{"default"}, targets[2]["model-a"])
	assert.Equal(t, []string{"default"}, targets[2]["model-b"])
}

func TestValidateFingerprintTaskResultRejectsOversizedStoredResult(t *testing.T) {
	result := fingerprintTaskResult{Entries: []fingerprintTaskEntry{{Model: strings.Repeat("m", maxFingerprintTaskResultBytes)}}}
	require.ErrorContains(t, validateFingerprintTaskResult(result), "storage limit")
}
