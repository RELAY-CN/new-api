package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayClientCancellationDoesNotBlameChannel(t *testing.T) {
	h := newRelayHarness(t)
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
	retries := common.RetryTimes
	common.RetryTimes = 1
	t.Cleanup(func() { common.RetryTimes = retries })

	started, stopped := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(upstream.Close)
	channel := h.newChannel(constant.ChannelTypeOpenAI, "test")
	channel.BaseURL = &upstream.URL
	h.install(t, channel)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.gateway.URL+"/v1/chat/completions", strings.NewReader(relayTestBody))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+relayTestToken)
	request.Header.Set("Content-Type", "application/json")
	finished := make(chan error, 1)
	go func() {
		response, err := http.DefaultClient.Do(request)
		if response != nil {
			response.Body.Close()
		}
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not receive request")
	}
	cancel()
	require.ErrorIs(t, <-finished, context.Canceled)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not stop after client cancellation")
	}
	h.waitIdle(t)
	assert.EqualValues(t, 1, calls.Load())
	var failures int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ? AND type = ?", channel.Id, model.LogTypeError).Count(&failures).Error)
	assert.Zero(t, failures, "client cancellation must not be recorded as a channel failure")

	// 活跃客户端的真实上游故障仍应重试。
	channel.BaseURL = &h.upstream.URL
	h.install(t, channel)
	require.NoError(t, h.newChannel(channel.Type, "alternate").Insert())
	model.InitChannelCache()
	h.upstream.respond = func(w http.ResponseWriter, attempt int, request capturedRequest) {
		if attempt == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"message":"temporary failure","type":"server_error"}}`)
			return
		}
		writeChat(w, request)
	}
	result := h.post(t, "/v1/chat/completions", relayTestBody)
	assert.Equal(t, http.StatusOK, result.status, result.body)
	assert.Len(t, h.upstream.captured(), 2)
}

func TestImageSVGAuthorBilling(t *testing.T) {
	h := newRelayHarness(t)
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error { saved[key] = value; return nil }))
	prices := ratio_setting.ModelPrice2JSONString()
	selfUse := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = selfUse
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"svg-image":"tiered_expr","svg-author":"tiered_expr","fixed-author":"tiered_expr","mixed-author":"tiered_expr","expensive-author":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"svg-image":"tier(\"image\",p*5+c*30)","svg-author":"tier(\"author\",p*0.75+c*4.5)","fixed-author":"param(\"output_format\") == \"svg\" ? tier(\"fixed\",fixed(0.01)) : tier(\"token\",p)","mixed-author":"len == 0 ? tier(\"fixed\",fixed(0.01)) : tier(\"token\",p)","expensive-author":"tier(\"author\",fixed(201))"}`,
	}))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"legacy-author":0.01,"free-image":0}`))
	channel := h.newChannel(constant.ChannelTypeOpenAI, "test")
	channel.Models = "svg-image"
	h.install(t, channel)
	const path = "/v1/images/generations"
	const prefix = `{"model":"svg-image","prompt":"circle","output_format":"svg"`
	for _, tc := range []struct {
		name, suffix string
		status       int
	}{
		{"missing author", `}`, http.StatusBadRequest},
		{"unpriced in self-use", `,"svg":{"model":"unpriced-author"}}`, http.StatusBadRequest},
		{"multiple images", `,"n":2,"svg":{"model":"svg-author"}}`, http.StatusBadRequest},
		{"client stream", `,"stream":true,"svg":{"model":"svg-author"}}`, http.StatusBadRequest},
		{"insufficient balance", `,"svg":{"model":"expensive-author"}}`, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := h.post(t, path, prefix+tc.suffix)
			assert.Equal(t, tc.status, result.status, result.body)
			assert.Zero(t, result.quota)
			assert.Empty(t, h.upstream.captured())
		})
	}
	const response = `{"data":[{"b64_json":"PHN2Zy8+"}],"usage":{"input_tokens":89,"output_tokens":824},"svg_usage":{"model":"response-model-must-not-reprice","input_tokens":1599,"output_tokens":155,"reasoning_tokens":80,"total_tokens":99999}}`
	h.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, response)
	}
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeNewAPI, constant.ChannelTypeAdvancedCustom} {
		t.Run(fmt.Sprint(channelType), func(t *testing.T) {
			channel.Type = channelType
			channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: path, UpstreamPath: path}}}})
			h.install(t, channel)
			before, err := model.GetUserQuota(h.userID, true)
			require.NoError(t, err)
			result := h.post(t, path, prefix+`,"svg":{"model":"svg-author"}}`)
			require.Equal(t, http.StatusOK, result.status, result.body)
			assert.JSONEq(t, response, result.body)
			assert.Equal(t, 13531, result.quota)
			assert.Equal(t, result.quota, result.log.Quota)
			after, err := model.GetUserQuota(h.userID, true)
			require.NoError(t, err)
			assert.Equal(t, 13531, before-after)
			assert.Equal(t, "svg-author", ojson.Get(result.log.Other, "svg_author.billing_model").String())
			assert.EqualValues(t, 1754, ojson.Get(result.log.Other, "svg_author.usage.total_tokens").Int())
			assert.EqualValues(t, 948, ojson.Get(result.log.Other, "svg_author.quota").Int())
		})
	}
	plain := h.post(t, path, `{"model":"svg-image","prompt":"circle","output_format":"png"}`)
	assert.Equal(t, 12583, plain.quota)
	assert.False(t, ojson.Get(plain.log.Other, "svg_author").Exists())
	for _, override := range []string{`{"svg":{"model":"another-author"}}`, `{"stream":true}`, `{"output_format":"png"}`} {
		channel.ParamOverride = &override
		h.install(t, channel)
		h.upstream.reset()
		result := h.post(t, path, prefix+`,"svg":{"model":"svg-author"}}`)
		assert.Equal(t, http.StatusBadRequest, result.status, result.body)
		assert.Zero(t, result.quota)
		assert.Empty(t, h.upstream.captured())
	}
	channel.ParamOverride = nil
	h.install(t, channel)
	for _, passthrough := range []bool{false, true} {
		channel.Type = constant.ChannelTypeOpenAI
		channel.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: passthrough})
		h.install(t, channel)
		h.upstream.reset()
		contentType, body := multipartRequest(t, map[string]string{"model": "svg-image", "prompt": "circle", "output_format": "svg", "svg": `{"model":"svg-author"}`}, formFile{field: "image", filename: "input.png", contentType: "image/png", content: []byte("image")})
		result := h.send(t, "/v1/images/edits", contentType, body)
		assert.Equal(t, http.StatusBadRequest, result.status, result.body)
		assert.Zero(t, result.quota)
		assert.Empty(t, h.upstream.captured())
	}
	channel.SetSetting(dto.ChannelSettings{})
	h.install(t, channel)
	for _, tc := range []struct {
		author, usage string
		extra         int
	}{
		{"fixed-author", "", 5000}, {"legacy-author", "", 5000}, {"mixed-author", "", 0},
		{"svg-author", `,"svg_usage":{"input_tokens":-1,"output_tokens":4}`, 0},
		{"svg-author", `,"svg_usage":{"input_tokens":1,"output_tokens":4,"reasoning_tokens":5}`, 0},
		{"svg-author", `,"svg_usage":{"input_tokens":2147483648,"output_tokens":4}`, 0},
		{"svg-author", `,"svg_usage":{"input_tokens":1}`, 0},
		{"mixed-author", `,"svg_usage":{"input_tokens":0,"output_tokens":0}`, 5000},
	} {
		h.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"b64_json":"ok"}],"usage":{"input_tokens":89,"output_tokens":824}`+tc.usage+`}`)
		}
		result := h.post(t, path, prefix+`,"svg":{"model":"`+tc.author+`"}}`)
		require.Equal(t, http.StatusOK, result.status, result.body)
		assert.Equal(t, 12583+tc.extra, result.quota, tc.author+tc.usage)
		assert.EqualValues(t, tc.extra, ojson.Get(result.log.Other, "svg_author.quota").Int())
	}
	h.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: unexpected SVG stream\n\n")
	}
	stream := h.post(t, path, prefix+`,"svg":{"model":"fixed-author"}}`)
	assert.Equal(t, http.StatusBadGateway, stream.status, stream.body)
	assert.NotContains(t, stream.body, "unexpected SVG stream")
	assert.Zero(t, stream.quota, "both reservations must be refunded")
	channel.Models = "free-image"
	h.install(t, channel)
	h.upstream.reset()
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", h.tokenID).Update("remain_quota", 10_000_000).Error)
	limited := h.post(t, path, `{"model":"free-image","prompt":"circle","output_format":"svg","svg":{"model":"expensive-author"}}`)
	assert.Equal(t, http.StatusForbidden, limited.status, limited.body)
	assert.Zero(t, limited.quota)
	assert.Empty(t, h.upstream.captured())
}

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}, &model.Option{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	})
}
