package controller

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatToImageRelay(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Log{}, &model.SystemTask{}))
	previousBatch, previousRetry, previousLog := common.BatchUpdateEnabled, common.RetryTimes, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.RetryTimes, common.LogConsumeEnabled = false, 0, false
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.RetryTimes, common.LogConsumeEnabled = previousBatch, previousRetry, previousLog
	})
	allowPrivateTaskMediaTest(t)
	previousLimit := constant.MaxFileDownloadMB
	constant.MaxFileDownloadMB = 1
	t.Cleanup(func() { constant.MaxFileDownloadMB = previousLimit })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2.6":0.02,"art":0.02,"gpt-4o":0.02}`))
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "image-test", Group: "default", Quota: 1_000_000}).Error)
	token := model.Token{UserId: 7, RemainQuota: 1_000_000}
	require.NoError(t, db.Create(&token).Error)
	const (
		chat        = "/v1/chat/completions"
		generations = "/v1/images/generations"
		edits       = "/v1/images/edits"
		enabled     = `{"chat_to_image_enabled":true}`
		text        = `{"model":"gpt-image-2.6","messages":[{"role":"user","content":"cat"}]}`
		two         = `{"model":"gpt-image-2.6","messages":[{"role":"user","content":"cat"}],"n":2}`
		png         = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
		dataURI     = "data:image/png;base64," + png
		usage       = `"usage":{"input_tokens":3,"output_tokens":5}`
		image       = `{"data":[{"b64_json":"` + png + `"}],` + usage + `}`
		answer      = `{"model":"gpt-image-2.6","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`
	)
	pixel, err := base64.StdEncoding.DecodeString(png)
	require.NoError(t, err)
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pixel)
	}))
	defer media.Close()
	for _, tc := range []struct {
		name, path, setting, body, wantPath, wantBody, reply string
		firstPath                                            string
		multiple                                             bool
		status, channelType                                  int
	}{
		{name: "generation", path: chat, setting: enabled, body: `{"model":"gpt-image-2.6","messages":[{"role":"system","content":"private"},{"role":"user","content":"history"},{"role":"user","content":"cat"}],"size":"1024x1024","quality":"high","n":2,"temperature":0.8}`,
			wantPath: generations, wantBody: `{"model":"gpt-image-2.6","prompt":"cat","size":"1024x1024","quality":"high","n":2}`, reply: image, status: 200},
		{name: "streaming edit via alias", path: chat, setting: enabled, body: `{"model":"art","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":[{"type":"text","text":"draw"},{"type":"image_url","image_url":{"url":"` + dataURI + `"}},{"type":"text","text":"cat"}]}]}`,
			wantPath: edits, wantBody: `{"model":"gpt-image-2.6","prompt":"draw\ncat","images":[{"image_url":"` + dataURI + `"}],"n":1}`, reply: image, status: 200},
		{name: "streaming multiple images", channelType: constant.ChannelTypeSub2API, path: chat, setting: enabled, body: `{"stream":true,"stream_options":{"include_usage":false},` + two[1:], wantPath: generations,
			reply: `{"data":[{"b64_json":"` + png + `"},{"b64_json":"` + dataURI + `"}],` + usage + `}`, status: 200, multiple: true},
		{name: "download image URL", channelType: constant.ChannelTypeNewAPI, path: chat, setting: enabled, body: text, wantPath: generations, reply: `{"data":{"url":"` + media.URL + `"},` + usage + `}`, status: 200},
		{name: "Azure deployment", channelType: constant.ChannelTypeAzure, path: chat, setting: enabled, body: text, wantPath: "/openai/deployments/gpt-image-2.6/images/generations", reply: image, status: 200},
		{name: "split image", path: chat, setting: enabled, body: text, wantPath: generations, reply: `{"data":[{"url":"https://invalid.invalid/"},{"b64_json":"` + png + `"}],` + usage + `}`, status: 200},
		{name: "off by default", path: chat, body: text, wantPath: chat, reply: answer, status: 200},
		{name: "body passthrough", path: chat, setting: `{"chat_to_image_enabled":true,"pass_through_body_enabled":true}`, body: text, wantPath: chat, wantBody: text, reply: answer, status: 200},
		{name: "text model", path: chat, setting: enabled, body: strings.Replace(text, "gpt-image-2.6", "gpt-4o", 1), wantPath: chat, reply: answer, status: 200},
		{name: "native images", path: generations, setting: enabled, body: `{"model":"gpt-image-2.6","prompt":"cat"}`, wantPath: generations, reply: image, status: 200},
		{name: "empty prompt", path: chat, setting: enabled, body: strings.Replace(text, "cat", "  ", 1), status: 400},
		{name: "oversized count", path: chat, setting: enabled, body: `{"n":129,` + text[1:], status: 400},
		{name: "negative count", path: chat, setting: enabled, body: `{"n":-1,` + text[1:], status: 400},
		{name: "invalid reference", path: chat, setting: enabled, body: `{"model":"art","messages":[{"role":"user","content":[{"type":"text","text":"draw"},{"type":"image_url","image_url":{"url":"not a URL"}}]}]}`, status: 400},
		{name: "no image", path: chat, setting: enabled, body: text, wantPath: generations, reply: `{"data":[{"revised_prompt":"cat"}]}`, status: 502},
		{name: "invalid image", path: chat, setting: enabled, body: text, wantPath: generations, reply: `{"data":[{"b64_json":"not an image"}]}`, status: 502},
		{name: "upstream error", path: chat, setting: enabled, body: text, wantPath: generations, reply: `{"error":{"message":"no image generated","type":"invalid_request_error"}}`, status: 502},
		{name: "truncated JSON stops retry", path: chat, setting: enabled, body: text, firstPath: generations, reply: `{"data":[`, status: 502},
		{name: "retry from chat to images", path: chat, setting: enabled, body: two, firstPath: chat, wantPath: generations,
			wantBody: `{"model":"gpt-image-2.6","prompt":"cat","n":2}`, reply: image, status: 200},
		{name: "retry from images to chat", path: chat, body: two, firstPath: generations, wantPath: chat, wantBody: two, reply: answer, status: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before model.User
			require.NoError(t, db.First(&before, 7).Error)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.wantPath, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path != tc.wantPath {
					http.Error(w, "Not found", http.StatusNotFound)
					return
				}
				if tc.wantBody != "" {
					data, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					assert.JSONEq(t, tc.wantBody, string(data))
				}
				if tc.wantPath != chat {
					assert.NotEqual(t, "text/event-stream", r.Header.Get("Accept"))
				}
				if tc.wantPath == generations && ojson.Get(tc.body, "n").Int() == 2 {
					var reserved model.User
					assert.NoError(t, db.First(&reserved, 7).Error)
					assert.Equal(t, before.Quota-20_000, reserved.Quota, "reserve both images before submission")
				}
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer upstream.Close()
			channel := model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Key: "fixture", BaseURL: &upstream.URL,
				Setting: &tc.setting, ModelMapping: common.GetPointer(`{"art":"gpt-image-2.6"}`)}
			if tc.channelType != 0 {
				channel.Type, channel.CreatedTime = tc.channelType, constant.AzureNoRemoveDotTime
			}
			if tc.firstPath != "" {
				common.RetryTimes = 1
				t.Cleanup(func() { common.RetryTimes = 0 })
				// 首个渠道只在上下文中，重试时数据库中仅有一个可选渠道。
				fallback := model.Channel{Id: 2, Type: constant.ChannelTypeOpenAI, Key: "fixture", Group: "default",
					Status: common.ChannelStatusEnabled, Models: "gpt-image-2.6", Setting: &tc.setting, BaseURL: &upstream.URL}
				require.NoError(t, db.Save(&fallback).Error)
				require.NoError(t, fallback.UpdateAbilities(db))
				first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, tc.firstPath, r.URL.Path)
					if tc.wantPath == "" {
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, tc.reply)
						return
					}
					http.Error(w, "upstream failed", http.StatusInternalServerError)
				}))
				defer first.Close()
				channel.BaseURL, channel.Setting = &first.URL, nil
				if tc.firstPath == generations {
					channel.Setting = common.GetPointer(enabled)
				}
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			defer service.CleanupFileSources(c)
			defer common.CleanupBodyStorage(c)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			if ojson.Get(tc.body, "stream").Bool() {
				c.Request.Header.Set("Accept", "text/event-stream")
			}
			common.SetContextKey(c, constant.ContextKeyUserId, 7)
			common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, ojson.Get(tc.body, "model").String()))
			format := types.RelayFormatOpenAI
			if tc.path == generations {
				format = types.RelayFormatOpenAIImage
			}
			Relay(c, format)
			body := recorder.Body.String()
			assert.Equal(t, tc.status, recorder.Code, body)
			assert.Equal(t, tc.path, c.Request.URL.Path)
			wantQuota := before.Quota
			if tc.status == 200 {
				wantQuota -= 10_000
				if tc.multiple {
					wantQuota -= 10_000
				}
			}
			// 失败退款异步执行，等钱包和令牌都恢复再进入下一用例。
			require.EventuallyWithT(t, func(check *assert.CollectT) {
				var user model.User
				var current model.Token
				assert.NoError(check, db.First(&user, 7).Error)
				assert.NoError(check, db.First(&current, token.Id).Error)
				assert.Equal(check, wantQuota, user.Quota)
				assert.Equal(check, wantQuota, current.RemainQuota)
			}, time.Second, 10*time.Millisecond)
			if tc.status != 200 {
				return
			}
			switch {
			case tc.path == generations:
				assert.JSONEq(t, image, body)
			case tc.wantPath == chat:
				assert.Equal(t, "hello", ojson.Get(body, "choices.0.message.content").String())
			case ojson.Get(tc.body, "stream").Bool():
				assert.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
				assert.Contains(t, body, `"images":[{"type":"image_url","image_url":{"url":"`+dataURI+`"}}]`)
				assert.Contains(t, body, `"model":"`+ojson.Get(tc.body, "model").String()+`"`)
				assert.Contains(t, body, `"finish_reason":"stop"`)
				if tc.multiple {
					assert.Equal(t, 2, strings.Count(body, dataURI))
					assert.Contains(t, body, `"content":"\n"`)
					assert.NotContains(t, body, `"usage":{`)
				} else {
					assert.Contains(t, body, `"total_tokens":8`)
				}
				assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"))
			default:
				assert.Equal(t, "chat.completion", ojson.Get(body, "object").String())
				assert.Equal(t, dataURI, ojson.Get(body, "choices.0.message.images.0.image_url.url").String())
				assert.Len(t, ojson.Get(body, "choices.0.message.images").Array(), 1)
				assert.Equal(t, int64(8), ojson.Get(body, "usage.total_tokens").Int())
			}
		})
	}
}
