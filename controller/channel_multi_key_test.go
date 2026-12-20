package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMultiKeySessionRouting(t *testing.T) {
	setupChannelCreateTest(t)
	affinity := operation_setting.GetChannelAffinitySetting()
	previous := *affinity
	t.Cleanup(func() { *affinity = previous })
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
			common.MemoryCacheEnabled = cached
			const name = "multi-key-session"
			ch := &model.Channel{Name: name, Type: 1, Models: name, Group: "default", Key: "account-a\naccount-b",
				Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling}}
			require.NoError(t, ch.Insert())
			t.Cleanup(func() { require.NoError(t, ch.Delete()); model.InitChannelCache() })
			model.InitChannelCache()
			*affinity = operation_setting.ChannelAffinitySetting{Enabled: true, DefaultTTLSeconds: 60, SwitchOnSuccess: true,
				Rules: []operation_setting.ChannelAffinityRule{{Name: name, ModelRegex: []string{name}, SessionMode: "prefer",
					KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}}}
			pinned := false
			pick := func(session string, want string) *gin.Context {
				t.Helper()
				c := newPinRetryContext()
				if pinned {
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: ch.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken})
				}
				c.Request.Header.Set("X-Session", t.Name()+session)
				t.Cleanup(func() { service.ReleaseChannelCapacity(c); service.ClearCurrentChannelAffinityCache(c) })
				selected, _, err := service.SelectChannelForRequest(c, name, &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: name})
				if want == "" {
					require.NotNil(t, err)
					assert.Equal(t, "strict_session_binding_unavailable", err.Message)
					return c
				}
				require.Nil(t, err)
				require.Nil(t, middleware.SetupContextForSelectedChannel(c, selected, name))
				assert.Equal(t, want, common.GetContextKeyString(c, constant.ContextKeyChannelKey))
				return c
			}
			first := pick("a", "account-a")
			overlap := pick("a", "account-a")
			service.RecordChannelAffinity(first, ch.Id)
			service.ReleaseChannelCapacity(first)
			service.ReleaseChannelCapacity(overlap)
			pinned = true
			service.ReleaseChannelCapacity(pick("a", "account-a"))
			pinned = false
			service.ReleaseChannelCapacity(pick("a", "account-a"))
			next := pick("b", "account-b")
			service.RecordChannelAffinity(next, ch.Id)
			service.ReleaseChannelCapacity(next)
			setKeys := func(keys string) {
				require.NoError(t, model.DB.Model(ch).Updates(map[string]any{"key": keys, "channel_info": ch.ChannelInfo}).Error)
				model.InitChannelCache()
			}
			setKeys("account-b\naccount-a")
			service.ReleaseChannelCapacity(pick("a", "account-a"))
			affinity.Rules[0].SessionMode = "strict"
			ch.ChannelInfo.MultiKeyStatusList = map[int]int{1: common.ChannelStatusManuallyDisabled}
			setKeys("account-b\naccount-a")
			pick("a", "")
			pinned = true
			pick("a", "")
			pinned = false
			affinity.Rules[0].SessionMode = "prefer"
			ch.ChannelInfo.MultiKeyStatusList = nil
			ch.ChannelInfo.MultiKeySize = 1
			setKeys("account-a")
			service.ReleaseChannelCapacity(pick("b", "account-a"))
			affinity.Rules[0].SessionMode = "off"
			ch.ChannelInfo.MultiKeySize = 2
			setKeys("account-a\naccount-b")
			service.ReleaseChannelCapacity(pick("a", "account-a"))
			service.ReleaseChannelCapacity(pick("a", "account-b"))
		})
	}
}

func TestMultiKeyMetadata(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	create := func(info model.ChannelInfo, success bool) int {
		t.Helper()
		body, err := common.Marshal(AddChannelRequest{Mode: "multi_to_single", MultiKeyMode: constant.MultiKeyModePolling, Channel: &model.Channel{
			Name: t.Name(), Type: 1, Models: "test-model", Group: "default", Key: "one\n\ntwo\ntwo", ChannelInfo: info,
		}})
		require.NoError(t, err)
		response := postAddChannel(t, rootID, common.RoleRootUser, string(body))
		var result struct {
			Success bool
			Data    struct{ ID int }
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		if result.Data.ID != 0 {
			t.Cleanup(func() { _, err := model.BatchDeleteChannels([]int{result.Data.ID}); require.NoError(t, err) })
		}
		assert.Equal(t, success, result.Success, response.Body.String())
		return result.Data.ID
	}
	for _, invalid := range []model.ChannelInfo{
		{MultiKeyWeight: map[int]int{0: 0}}, {MultiKeyWeight: map[int]int{0: model.MaxMultiKeyWeight + 1}},
		{MultiKeyRemark: map[int]string{0: strings.Repeat("注", 256)}}, {MultiKeyWeight: map[int]int{1: 1}},
		{MultiKeyRemark: map[int]string{-1: "invalid"}}, {MultiKeyRemark: map[int]string{4: "invalid"}},
		{MultiKeyMaxConcurrency: map[int]int{0: -1}}, {MultiKeyMaxConcurrency: map[int]int{1: 5}},
	} {
		create(invalid, false)
	}
	id := create(model.ChannelInfo{MultiKeyWeight: map[int]int{2: 3, 3: 5}, MultiKeyRemark: map[int]string{3: "  备用  "}, MultiKeyMaxConcurrency: map[int]int{2: 8, 3: 3}}, true)
	var maxConcurrency *int
	manage := func(action string, weight *int, remark *string, success bool) []KeyStatus {
		t.Helper()
		body, err := common.Marshal(MultiKeyManageRequest{ChannelId: id, Action: action, KeyIndex: common.GetPointer(1), Weight: weight, Remark: remark, MaxConcurrency: maxConcurrency})
		require.NoError(t, err)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Set("id", rootID)
		c.Set("role", common.RoleRootUser)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(body))
		ManageMultiKeys(c)
		var result struct {
			Success bool
			Data    MultiKeyStatusResponse
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
		require.Equal(t, success, result.Success, recorder.Body.String())
		return result.Data.Keys
	}
	keys := manage("get_key_status", nil, nil, true)
	require.Len(t, keys, 3)
	assert.Equal(t, 1, keys[0].Weight)
	assert.Equal(t, 3, keys[1].Weight)
	assert.Equal(t, 8, keys[1].MaxConcurrency)
	assert.Equal(t, "备用", keys[2].Remark)
	manage("update_key_metadata", common.GetPointer(0), nil, false)
	manage("update_key_metadata", nil, common.GetPointer(strings.Repeat("注", 256)), false)
	manage("update_key_metadata", common.GetPointer(7), common.GetPointer("主账号"), true)
	maxConcurrency = common.GetPointer(-1)
	manage("update_key_metadata", nil, nil, false)
	maxConcurrency = common.GetPointer(0)
	manage("update_key_metadata", nil, nil, true)
	maxConcurrency = nil
	manage("update_key_metadata", nil, common.GetPointer(""), true)
	keys = manage("get_key_status", nil, nil, true)
	assert.Equal(t, 7, keys[1].Weight)
	assert.Zero(t, keys[1].MaxConcurrency)
	assert.Empty(t, keys[1].Remark)
	manage("disable_key", nil, nil, true)
	manage("delete_key", nil, nil, true)
	keys = manage("get_key_status", nil, nil, true)
	require.Len(t, keys, 2)
	assert.Equal(t, 5, keys[1].Weight)
	assert.Equal(t, 3, keys[1].MaxConcurrency)
	assert.Equal(t, "备用", keys[1].Remark)
	assert.Equal(t, common.ChannelStatusEnabled, keys[1].Status)
}

func TestMultiKeyEnableRestoresOnlyExhaustedChannels(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousCache, previousRedis, previousSQLite := common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled, common.SQLitePath
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousType, previousLogType)
		common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled, common.SQLitePath = previousMaster, previousCache, previousRedis, previousSQLite
	})
	t.Setenv("SQL_DSN", os.Getenv("TEST_CHANNEL_SQL_DSN"))
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled = false, false, false
	common.SQLitePath = filepath.Join(t.TempDir(), "channel.db")
	require.NoError(t, model.InitDB())
	database := model.DB
	sqlDB, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	model.LOG_DB = database
	common.SetLogDatabaseType(common.MainDatabaseType())
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}, &model.Log{}, &model.AuditLog{}))
	root := &model.User{Username: "multi-key-review-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(root).Error)
	t.Cleanup(func() { require.NoError(t, database.Unscoped().Delete(root).Error) })
	versionQuery := "SELECT VERSION()"
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		versionQuery = "SELECT sqlite_version()"
	}
	var version string
	require.NoError(t, database.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database=%s version=%s", common.MainDatabaseType(), version)

	for _, cacheEnabled := range []bool{false, true} {
		for _, action := range []string{"enable_key", "enable_all_keys"} {
			for _, tc := range []struct {
				name           string
				initialStatus  int
				autoExhaust    bool
				manualOverride string
				wantStatus     int
			}{
				{name: "key exhaustion restores", initialStatus: common.ChannelStatusEnabled, wantStatus: common.ChannelStatusEnabled},
				{name: "manual disable is preserved", initialStatus: common.ChannelStatusManuallyDisabled, wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "manual disable after exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, manualOverride: "status", wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "tag disable after exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, manualOverride: "tag", wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "auto key exhaustion restores", initialStatus: common.ChannelStatusEnabled, autoExhaust: true, wantStatus: common.ChannelStatusEnabled},
				{name: "auto disable for another reason is preserved", initialStatus: common.ChannelStatusAutoDisabled, wantStatus: common.ChannelStatusAutoDisabled},
				{name: "manual disable after auto exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, autoExhaust: true, manualOverride: "status", wantStatus: common.ChannelStatusManuallyDisabled},
				{name: "tag disable after auto exhaustion is preserved", initialStatus: common.ChannelStatusEnabled, autoExhaust: true, manualOverride: "tag", wantStatus: common.ChannelStatusManuallyDisabled},
			} {
				t.Run(fmt.Sprintf("cache=%t/%s/%s", cacheEnabled, action, tc.name), func(t *testing.T) {
					common.MemoryCacheEnabled = cacheEnabled
					tag := t.Name()
					channel := &model.Channel{Name: t.Name(), Type: 1, Key: "key-one\nkey-two", Status: tc.initialStatus, Models: "test-model", Group: "default", Tag: &tag,
						ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyStatusList: map[int]int{1: common.ChannelStatusManuallyDisabled}},
					}
					require.NoError(t, channel.Insert())
					t.Cleanup(func() {
						require.NoError(t, channel.Delete())
						model.InitChannelCache()
					})
					operations := []string{"disable_key", action}
					if tc.autoExhaust {
						// Key two is already disabled, so a request failure on key
						// one disables the whole channel automatically.
						model.InitChannelCache()
						require.True(t, model.UpdateChannelStatus(channel.Id, "key-one", common.ChannelStatusAutoDisabled, "provider rejected key"))
						exhausted, err := model.GetChannelById(channel.Id, true)
						require.NoError(t, err)
						require.Equal(t, common.ChannelStatusAutoDisabled, exhausted.Status)
						operations = []string{action}
					}
					for _, operation := range operations {
						if operation == action {
							if tc.manualOverride == "status" {
								model.UpdateChannelStatus(channel.Id, "", common.ChannelStatusManuallyDisabled, "manual operation")
							} else if tc.manualOverride == "tag" {
								require.NoError(t, model.DisableChannelByTag(tag))
							}
						}
						payload, err := common.Marshal(MultiKeyManageRequest{ChannelId: channel.Id, Action: operation, KeyIndex: common.GetPointer(0)})
						require.NoError(t, err)
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Set("id", root.Id)
						c.Set("role", common.RoleRootUser)
						c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key", bytes.NewReader(payload))
						c.Request.Header.Set("Content-Type", "application/json")
						ManageMultiKeys(c)
						var result struct {
							Success bool `json:"success"`
						}
						require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
						require.True(t, result.Success, recorder.Body.String())
					}
					loaded, err := model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, tc.wantStatus, loaded.Status)
					if tc.wantStatus == common.ChannelStatusEnabled {
						assert.Equal(t, "", loaded.GetOtherInfo()["status_reason"])
					}
					assert.NotContains(t, loaded.ChannelInfo.MultiKeyStatusList, 0)
					assert.NotContains(t, loaded.ChannelInfo.MultiKeyDisabledReason, 0)
					assert.NotContains(t, loaded.ChannelInfo.MultiKeyDisabledTime, 0)
					var ability model.Ability
					require.NoError(t, database.Where("channel_id = ?", channel.Id).First(&ability).Error)
					assert.Equal(t, tc.wantStatus == common.ChannelStatusEnabled, ability.Enabled)
				})
			}
		}
	}
}
