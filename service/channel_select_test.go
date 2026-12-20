package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionWeightedRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprint(cached), func(t *testing.T) {
			db := setupChannelSelectAutoGroupsTest(t)
			common.MemoryCacheEnabled = cached
			name := t.Name()
			for _, id := range []int{1, 2, 3, 4} {
				createChannelSelectAutoGroupsChannel(t, db, id, "default", name)
			}
			set := func(id, priority, weight int) {
				fields := map[string]any{"priority": priority, "weight": weight}
				require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", id).Updates(fields).Error)
				require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", id).Updates(fields).Error)
			}
			pick := func(failed ...int) int {
				c := newCapacityRequest(t, 1)
				for _, id := range failed {
					AppendUsedChannel(c, id)
					GetChannelConstraints(c).AddFilter(dto.ChannelFilter{Kind: dto.FilterFailedChannels, FailedChannelID: id})
				}
				ch, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "default", ModelName: name, Retry: common.GetPointer(len(failed))})
				require.NoError(t, err)
				require.NotNil(t, ch)
				return ch.Id
			}
			for _, id := range []int{1, 2, 3} {
				set(id, 2, 0)
			}
			set(4, 1, 999)
			model.InitChannelCache()
			assert.Equal(t, []int{1, 2, 3, 1, 2, 3}, []int{pick(), pick(), pick(), pick(), pick(), pick()})
			assert.Equal(t, 3, pick(1, 2))
			assert.Equal(t, 4, pick(1, 2, 3))
			for i, weight := range []int{4, 1, 4} {
				set(i+1, 2, weight)
			}
			model.InitChannelCache()
			var counts [5]int
			for range 90 {
				counts[pick()]++
			}
			assert.Equal(t, [5]int{0, 40, 10, 40, 0}, counts)
			set(1, 2, 0)
			set(3, 1, 0)
			model.InitChannelCache()
			assert.Equal(t, []int{2, 1, 2}, []int{pick(), pick(), pick()})
		})
	}
}

func TestSessionWeightedRoutingOverlappingRequests(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	name := t.Name()
	for _, id := range []int{601, 602, 603} {
		createChannelSelectAutoGroupsChannel(t, db, id, "default", name)
	}
	model.InitChannelCache()
	affinity := operation_setting.GetChannelAffinitySetting()
	previous := *affinity
	t.Cleanup(func() { *affinity = previous })
	*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100,
		Rules: []operation_setting.ChannelAffinityRule{{Name: name, ModelRegex: []string{name}, SessionMode: "prefer", KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}}}
	pick := func(session string) (*gin.Context, int) {
		c := newCapacityRequest(t, 1)
		c.Request.Header.Set("X-Session", name+session)
		ch, _, err := WaitForChannel(c, name, &RetryParam{Ctx: c, TokenGroup: "default", ModelName: name})
		require.Nil(t, err)
		require.NotNil(t, ch)
		t.Cleanup(func() { ClearCurrentChannelAffinityCache(c) })
		return c, ch.Id
	}
	first, a := pick("a")
	second, again := pick("a")
	third, b := pick("b")
	assert.Equal(t, a, again, "同一会话的第二个请求早于第一个响应")
	assert.Equal(t, 601+(a-601+1)%3, b)
	RecordChannelAffinity(third, b)
	ReleaseChannelCapacity(third)
	resumed, bound := pick("b")
	assert.Equal(t, b, bound, "首个响应成功后应使用持久绑定，不能再消耗轮转份额")
	ReleaseChannelCapacity(resumed)
	ReleaseChannelCapacity(second)
	ReleaseChannelCapacity(first)
	policy := RequestPolicy(first)
	policy.OutcomeRecorded = true
	RecordChannelAffinity(first, a)
	_, ok := GetPreferredChannelByAffinity(first, name, "default")
	assert.False(t, ok, "流式响应失败不能持久绑定渠道")
}

func TestChannelCapacityRouting(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	const modelName = "capacity-routing"
	for i, id := range []int{501, 502} {
		createChannelSelectAutoGroupsChannel(t, db, id, "default", modelName)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", id).Updates(map[string]any{"setting": `{"max_concurrency":1}`, "priority": 2 - i}).Error)
		require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", id).Update("priority", 2-i).Error)
	}
	model.InitChannelCache()
	newRequest := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		t.Cleanup(func() { ReleaseChannelCapacity(c) })
		return c
	}
	first, next := newRequest(), newRequest()
	param := &RetryParam{Ctx: first, TokenGroup: "default", ModelName: modelName}
	selected, _, selectErr := SelectChannelForRequest(first, modelName, param)
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, 501, selected.Id)

	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	t.Cleanup(func() { *affinity = previousAffinity })
	*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100,
		Rules: []operation_setting.ChannelAffinityRule{{Name: t.Name(), ModelRegex: []string{"^" + modelName + "$"}, SessionMode: "prefer", SkipRetryOnFailure: true,
			KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}}}
	next.Request.Header.Set("X-Session", t.Name())
	_, found := GetPreferredChannelByAffinity(next, modelName, "default")
	require.False(t, found)
	RecordChannelAffinity(next, 501)
	t.Cleanup(func() { ClearCurrentChannelAffinityCache(next) })
	param = &RetryParam{Ctx: next, TokenGroup: "default", ModelName: modelName}
	selected, _, selectErr = SelectChannelForRequest(next, modelName, param)
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, 502, selected.Id, "满载时下探下一优先级")
	assert.Zero(t, param.GetRetry(), "容量跳过不消耗重试次数")
	assert.Zero(t, next.GetInt(ginKeyChannelAffinityRetryOffset), "未使用的亲和渠道不能影响重试层级")
	assert.False(t, ShouldSkipRetryAfterChannelAffinityFailure(next))

	blocked := newRequest()
	_, _, selectErr = SelectChannelForRequest(blocked, modelName, &RetryParam{Ctx: blocked, TokenGroup: "default", ModelName: modelName})
	require.NotNil(t, selectErr)
	assert.Equal(t, http.StatusTooManyRequests, selectErr.StatusCode)
	GetChannelConstraints(blocked).AddPin(dto.ChannelPin{ChannelId: 501, Source: dto.PinSourceToken})
	_, _, selectErr = SelectChannelForRequest(blocked, modelName, &RetryParam{Ctx: blocked, TokenGroup: "default", ModelName: modelName})
	require.NotNil(t, selectErr)
	assert.Equal(t, http.StatusTooManyRequests, selectErr.StatusCode, "固定渠道也受容量限制")
	waiting := newRequest()
	result := make(chan *model.Channel, 1)
	go func() {
		ch, _, _ := WaitForChannel(waiting, modelName, &RetryParam{Ctx: waiting, TokenGroup: "default", ModelName: modelName})
		result <- ch
	}()
	require.Eventually(t, func() bool { return channelWaiters.count(502) == 1 }, time.Second, time.Millisecond)
	ReleaseChannelCapacity(next)
	resumed := <-result
	require.NotNil(t, resumed)
	assert.Equal(t, 502, resumed.Id)
	assert.Zero(t, channelWaiters.count(501))
	ReleaseChannelCapacity(first)
	selected, _, selectErr = SelectChannelForRequest(blocked, modelName, &RetryParam{Ctx: blocked, TokenGroup: "default", ModelName: modelName})
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, 501, selected.Id)
}

func TestMultiKeyCapacity(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", useRedis), func(t *testing.T) {
			oldEnabled, oldClient := common.RedisEnabled, common.RDB
			t.Cleanup(func() { common.RedisEnabled, common.RDB = oldEnabled, oldClient })
			common.RedisEnabled = useRedis
			if useRedis {
				common.RDB = redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
				t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
			}
			channel := &model.Channel{Id: 51234, Key: "first\nsecond", ChannelInfo: model.ChannelInfo{
				IsMultiKey: true, MultiKeySize: 2, MultiKeyMaxConcurrency: map[int]int{0: 1, 1: 1},
			}}
			first, next, blocked := newCapacityRequest(t, 1), newCapacityRequest(t, 2), newCapacityRequest(t, 3)
			t.Cleanup(func() {
				ReleaseChannelCapacity(first)
				ReleaseChannelCapacity(next)
				ReleaseChannelCapacity(blocked)
			})
			check := func(want int) {
				t.Helper()
				require.NoError(t, PopulateChannelConcurrency(t.Context(), []*model.Channel{channel}))
				require.NotNil(t, channel.CurrentConcurrency)
				assert.Equal(t, want, *channel.CurrentConcurrency)
			}
			ok, err := AcquireChannelCapacity(first, channel)
			require.NoError(t, err)
			require.True(t, ok)
			check(1)
			key, _, keyErr := SelectedChannelKey(first, channel)
			require.Nil(t, keyErr)
			ok, err = acquireChannelCapacity(blocked, channel, model.ChannelKeyFingerprint(key))
			require.NoError(t, err)
			assert.False(t, ok, "绑定的账号满载不能换号")
			check(1)
			ok, err = AcquireChannelCapacity(next, channel)
			require.NoError(t, err)
			require.True(t, ok)
			other, _, keyErr := SelectedChannelKey(next, channel)
			require.Nil(t, keyErr)
			assert.NotEqual(t, key, other)
			ok, err = AcquireChannelCapacity(blocked, channel)
			require.NoError(t, err)
			assert.False(t, ok)
			check(2)
			ReleaseChannelCapacity(first)
			channel.Setting = common.GetPointer(`{"max_concurrency":1}`)
			ok, err = AcquireChannelCapacity(blocked, channel)
			require.NoError(t, err)
			assert.False(t, ok, "账号有空位时仍受渠道总上限约束")
			check(1)
			ReleaseChannelCapacity(next)
			check(0)
			ok, err = acquireChannelCapacity(blocked, channel, model.ChannelKeyFingerprint(key))
			require.NoError(t, err)
			assert.True(t, ok)
		})
	}
}

func TestChannelCapacityRedis(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
		require.NoError(t, client.Close())
	})
	channel := &model.Channel{Id: 876543, Setting: common.GetPointer(`{"max_concurrency":1}`)}
	first, _ := gin.CreateTestContext(nil)
	first.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	parent := first.Request.Context()
	second, _ := gin.CreateTestContext(nil)
	second.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	t.Cleanup(func() { ReleaseChannelCapacity(first); ReleaseChannelCapacity(second) })
	ok, err := AcquireChannelCapacity(first, channel)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = AcquireChannelCapacity(first, channel)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = AcquireChannelCapacity(second, channel)
	require.NoError(t, err)
	assert.False(t, ok)
	requestCtx := first.Request.Context()
	ReleaseChannelCapacity(first)
	assert.ErrorIs(t, requestCtx.Err(), context.Canceled)
	assert.Equal(t, parent, first.Request.Context())
	ok, err = AcquireChannelCapacity(second, channel)
	require.NoError(t, err)
	assert.True(t, ok)
	ReleaseChannelCapacity(second)
	common.RDB = nil
	ok, err = AcquireChannelCapacity(first, channel)
	assert.False(t, ok)
	assert.ErrorIs(t, err, ErrChannelCapacityStore, "store failure must not fall back to local capacity")
}

func TestChannelCapacityLifecycle(t *testing.T) {
	previous := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previous })
	channel := &model.Channel{Id: 987654, Setting: common.GetPointer(`{"max_concurrency":1}`)}
	first, _ := gin.CreateTestContext(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(ctx)
	second, _ := gin.CreateTestContext(nil)
	second.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	t.Cleanup(func() { ReleaseChannelCapacity(first); ReleaseChannelCapacity(second) })
	for range 2 {
		ok, err := AcquireChannelCapacity(first, channel)
		require.NoError(t, err)
		require.True(t, ok, "preselection must reuse its slot")
	}
	ok, err := AcquireChannelCapacity(second, channel)
	require.NoError(t, err)
	assert.False(t, ok)
	ReleaseChannelCapacity(first)
	ReleaseChannelCapacity(first)
	ok, err = AcquireChannelCapacity(second, channel)
	require.NoError(t, err)
	require.True(t, ok)
	ReleaseChannelCapacity(second)
	ok, err = AcquireChannelCapacity(first, channel)
	require.NoError(t, err)
	require.True(t, ok)
	cancel()
	require.Eventually(t, func() bool {
		ok, err = AcquireChannelCapacity(second, channel)
		return err == nil && ok
	}, time.Second, time.Millisecond, "request cancellation must release the slot")
	ReleaseChannelCapacity(first)
	ReleaseChannelCapacity(second)
	channel.Setting = common.GetPointer(`{"max_concurrency":0}`)
	for range 2 {
		ok, err = AcquireChannelCapacity(second, channel)
		require.NoError(t, err)
		assert.True(t, ok)
	}
}

func TestPinnedTaskPluginChannelTypesUsesPinnedGenerationIndex(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(channelSelectTaskPluginSource("legacy-select", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	types, keys := pinnedTaskPluginIdentities(c, "legacy-select")
	assert.Equal(t, []int{constant.ChannelTypeKling}, types)
	assert.Equal(t, []string{"legacy-select"}, keys)
	types, keys = pinnedTaskPluginIdentities(c, "another-plugin")
	assert.Empty(t, types)
	assert.Empty(t, keys)
	types, keys = pinnedTaskPluginIdentities(nil, "legacy-select")
	assert.Empty(t, types)
	assert.Empty(t, keys)
}

func TestPinnedTaskPluginChannelTypesLeavesGenericChannelsKeyed(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(channelSelectTaskPluginSource("generic-select", constant.ChannelTypeTaskPlugin), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	types, keys := pinnedTaskPluginIdentities(c, "generic-select")
	assert.Empty(t, types)
	assert.Equal(t, []string{"generic-select"}, keys)
}

func TestPinnedTaskPluginChannelTypesIncludesSharedEndpointProviders(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(channelSelectEndpointPluginSource("gemini-select", constant.ChannelTypeGemini), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(channelSelectEndpointPluginSource("vertex-select", constant.ChannelTypeVertexAi), jsplugin.Options{})
	require.NoError(t, err)
	candidates := registry.Generation().LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
	})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
		Protocol:   candidates[0].Protocol,
		Operation:  candidates[0].Operation,
		Model:      "task-model",
		Candidates: candidates,
	})

	AppendTaskPluginIdentityFilter(c, candidates[0].Plugin.Meta.Key)
	filters := GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, []int{constant.ChannelTypeGemini, constant.ChannelTypeVertexAi}, filters[0].TaskPluginChannelTypes)
	assert.Equal(t, []string{"gemini-select", "vertex-select"}, filters[0].TaskPluginKeys)
}

func channelSelectTaskPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  %s
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelSelectChannelTypesField(channelType))
}

func channelSelectEndpointPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  %s
  models: ["task-model"],
  fetchMode: "per_task",
  protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
export const protocols = {openai_responses: {
  decodeRequest: function(ctx) { return {kind: "submit", model: "task-model", requestBody: ctx.body.value}; },
  renderEvents: function() { return {events: [], state: null, done: false}; },
  renderFinal: function() { return {output: []}; },
}};
`, key, key, channelSelectChannelTypesField(channelType))
}

func channelSelectChannelTypesField(channelType int) string {
	if channelType <= 0 || channelType == constant.ChannelTypeTaskPlugin {
		return ""
	}
	return fmt.Sprintf("channelTypes: [%d],", channelType)
}

func TestPinnedTaskPluginChannelTypesIncludesCompatibleTypes(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(channelSelectCompatiblePluginSource("sora-select", constant.ChannelTypeSora, constant.ChannelTypeOpenAI), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	types, keys := pinnedTaskPluginIdentities(c, "sora-select")
	assert.Equal(t, []int{constant.ChannelTypeSora, constant.ChannelTypeOpenAI}, types)
	assert.Equal(t, []string{"sora-select"}, keys)
}

func channelSelectCompatiblePluginSource(key string, channelType, compatibleType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d, %d],
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelType, compatibleType)
}

func TestSharedType61IdentityFilterContainsAllCandidateKeys(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		_, err := registry.Register(channelSelectEndpointPluginSource(key, 0), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: candidates[0].Plugin, Candidates: candidates})
	AppendTaskPluginIdentityFilter(c, "alpha")
	filters := GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, "alpha", filters[0].TaskPluginKey)
	assert.Equal(t, []string{"alpha", "beta"}, filters[0].TaskPluginKeys)
	assert.Empty(t, filters[0].TaskPluginChannelTypes)
}

func TestSharedNativeRouteIdentityFilterContainsAllCandidateKeys(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"route-alpha", "route-beta"} {
		_, err := registry.Register(fmt.Sprintf(`
export const meta = {apiVersion: 1, key: %q, name: %q, version: "1.0.0", author: {name: "Test"}, models: ["task-model"], fetchMode: "per_task",
	routes: [{method: "POST", path: "/probe/v1/jobs", type: "submit", decode: "decode", render: "render"}]};
export const native = {decode() { return {}; }, render() { return {}; }};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, key, key), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupDeclaredRoutes("POST", "/probe/v1/jobs")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Generation: generation, Plugin: candidates[0].Plugin, Route: candidates[0].Route, Candidates: candidates})
	AppendTaskPluginIdentityFilter(c, "route-alpha")
	filters := GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, "route-alpha", filters[0].TaskPluginKey)
	assert.Equal(t, []string{"route-alpha", "route-beta"}, filters[0].TaskPluginKeys)
}
