package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUserCapacity(t *testing.T, useRedis bool) (*gorm.DB, *miniredis.Miniredis) {
	t.Helper()
	oldDB, oldRedis, oldClient := model.DB, common.RedisEnabled, common.RDB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}))
	model.DB, common.RedisEnabled = db, useRedis
	globalConcurrencyState.Lock()
	globalConcurrencyState.active = 0
	globalConcurrencyState.users = make(map[string]int)
	globalConcurrencyState.revision = 0
	globalConcurrencyState.Unlock()
	var server *miniredis.Miniredis
	if useRedis {
		server = miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		common.RDB = client
		t.Cleanup(func() { require.NoError(t, client.Close()) })
	}
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, common.RDB = oldDB, oldRedis, oldClient
		require.NoError(t, sqlDB.Close())
	})
	return db, server
}

func newCapacityRequest(t *testing.T, userID int) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set("id", userID)
	t.Cleanup(func() { ReleaseChannelCapacity(c); ReleaseUserConcurrency(c) })
	return c
}

func TestUserConcurrencyLimitOfThree(t *testing.T) {
	for name, useRedis := range map[string]bool{"memory": false, "redis": true} {
		t.Run(name, func(t *testing.T) {
			db, _ := setupUserCapacity(t, useRedis)
			require.NoError(t, db.Create(&model.User{Id: 41, Username: "limited", MaxConcurrency: common.GetPointer(3)}).Error)
			first := newCapacityRequest(t, 41)
			require.NoError(t, AcquireUserConcurrency(first, 41))
			require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41))
			require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41))
			fourth := newCapacityRequest(t, 41)
			err := AcquireUserConcurrency(fourth, 41)
			require.ErrorIs(t, err, ErrUserConcurrencyLimit)
			assert.Equal(t, http.StatusTooManyRequests, UserConcurrencyAPIError(err).StatusCode)
			counts, err := GetUserConcurrencyStatus(t.Context(), []int{41, 42})
			require.NoError(t, err)
			assert.Equal(t, map[int]UserConcurrencyStatus{41: {Current: 3, Maximum: 3}, 42: {}}, counts)
			ReleaseUserConcurrency(first)
			counts, err = GetUserConcurrencyStatus(t.Context(), []int{41})
			require.NoError(t, err)
			assert.Equal(t, UserConcurrencyStatus{Current: 2, Maximum: 3}, counts[41])
			require.NoError(t, AcquireUserConcurrency(fourth, 41))
		})
	}
}

func TestUserConcurrencyReservations(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		name := "memory"
		if useRedis {
			name = "redis"
		}
		t.Run(name, func(t *testing.T) {
			db, _ := setupUserCapacity(t, useRedis)
			require.NoError(t, db.Create(&model.Option{Key: operation_setting.GlobalConcurrencyCapacityOptionKey, Value: "3"}).Error)
			require.NoError(t, db.Create(&model.User{Id: 41, Username: "reserved", MaxConcurrency: common.GetPointer(2), ReservedConcurrency: common.GetPointer(2)}).Error)
			ordinary := newCapacityRequest(t, 42)
			require.NoError(t, AcquireUserConcurrency(ordinary, 42))
			assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 43), 43), ErrUserConcurrencyLimit, "空闲保底不可被其他用户借走")
			first, second := newCapacityRequest(t, 41), newCapacityRequest(t, 41)
			require.NoError(t, AcquireUserConcurrency(first, 41))
			require.NoError(t, AcquireUserConcurrency(first, 41), "重复准入不能重复占位")
			require.NoError(t, AcquireUserConcurrency(second, 41))
			assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41), ErrUserConcurrencyLimit)
			active, capacity, err := GetConcurrencyStatus()
			require.NoError(t, err)
			assert.Equal(t, 3, active)
			assert.Equal(t, 3, capacity)
			ReleaseUserConcurrency(first)
			ReleaseUserConcurrency(first)
			assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 43), 43), ErrUserConcurrencyLimit)
			require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41))
		})
	}
}

func TestUserConcurrencyConfigRecovery(t *testing.T) {
	db, server := setupUserCapacity(t, true)
	require.NoError(t, db.Create(&model.Option{Key: operation_setting.GlobalConcurrencyCapacityOptionKey, Value: "2"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 41, Username: "reserved", ReservedConcurrency: common.GetPointer(2)}).Error)
	require.NoError(t, RebuildUserConcurrencyReservations())
	assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 42), 42), ErrUserConcurrencyLimit)
	server.FlushAll()
	assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 42), 42), ErrUserConcurrencyLimit, "Redis 丢失配置后先恢复保底再准入")

	// 模拟提交数据库后发布失败，下次准入按持久化版本自行恢复。
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 41).Update("reserved_concurrency", 0).Error)
	require.NoError(t, db.Model(&model.Option{}).Where(map[string]any{"key": model.ConcurrencyRevisionOptionKey}).Update("value", "2").Error)
	first := newCapacityRequest(t, 42)
	require.NoError(t, AcquireUserConcurrency(first, 42))
	// 迟到的旧快照不能恢复已撤销的保底。
	require.NoError(t, publishConcurrencyConfig.Run(context.Background(), common.RDB, []string{sharedConcurrencyConfigKey, sharedConcurrencyReservationsKey, sharedConcurrencyLimitsKey}, 1, 2, 41, 2, 0).Err())
	require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 43), 43))
}

func TestUserConcurrencyExpiryObservationAndRenewal(t *testing.T) {
	db, server := setupUserCapacity(t, true)
	now := time.Unix(1800000000, 0)
	server.SetTime(now)
	require.NoError(t, db.Create(&model.Option{Key: operation_setting.GlobalConcurrencyCapacityOptionKey, Value: "2"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 41, Username: "reserved", ReservedConcurrency: common.GetPointer(1)}).Error)
	first := newCapacityRequest(t, 41)
	require.NoError(t, AcquireUserConcurrency(first, 41))
	tokens, err := common.RDB.ZRange(context.Background(), sharedConcurrencyUserKey("41"), 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	server.SetTime(now.Add(61 * time.Second))
	users, err := GetUserConcurrencyStatus(t.Context(), []int{41})
	require.NoError(t, err)
	assert.Zero(t, users[41].Current)
	active, _, err := GetConcurrencyStatus()
	require.NoError(t, err)
	assert.Zero(t, active)
	ordinary := newCapacityRequest(t, 42)
	require.NoError(t, AcquireUserConcurrency(ordinary, 42))
	assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 43), 43), ErrUserConcurrencyLimit, "状态查询不能留下过期的保底用户计数")
	renewed, err := renewSharedConcurrencyLease.Run(context.Background(), common.RDB, sharedConcurrencyKeys("41"), tokens[0], "41", requestCapacityLeaseTTL.Milliseconds()).Int()
	require.NoError(t, err)
	assert.Zero(t, renewed, "已过期租约不能复活")
	ReleaseUserConcurrency(first)
	require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41))
}

func TestUserConcurrencyPoolEnableTracksExistingRequests(t *testing.T) {
	setupUserCapacity(t, false)
	previous := common.OptionMap
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() { common.OptionMap = previous })
	first := newCapacityRequest(t, 41)
	require.NoError(t, AcquireUserConcurrency(first, 41))
	require.NoError(t, model.UpdateOption(operation_setting.GlobalConcurrencyCapacityOptionKey, "1"))
	assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 42), 42), ErrUserConcurrencyLimit)
	ReleaseUserConcurrency(first)
	require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 42), 42))
}

func TestUserConcurrencyLocalCache(t *testing.T) {
	db, _ := setupUserCapacity(t, false)
	require.NoError(t, db.Create(&model.User{Id: 41, Username: "cached", MaxConcurrency: common.GetPointer(1)}).Error)
	require.NoError(t, RebuildUserConcurrencyReservations())
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("count_capacity_queries", func(*gorm.DB) { queries++ }))
	require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41))
	require.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41), ErrUserConcurrencyLimit)
	assert.Zero(t, queries)
}

func TestWaitForUserConcurrency(t *testing.T) {
	db, _ := setupUserCapacity(t, false)
	require.NoError(t, db.Create(&model.User{Id: 41, Username: "queue", MaxConcurrency: common.GetPointer(1)}).Error)
	first, second, third := newCapacityRequest(t, 41), newCapacityRequest(t, 41), newCapacityRequest(t, 41)
	require.NoError(t, WaitForUserConcurrency(first, 41))
	result := make(chan error, 1)
	go func() { result <- WaitForUserConcurrency(second, 41) }()
	require.Eventually(t, func() bool { return userWaiters.count(41) == 1 }, time.Second, time.Millisecond)
	ReleaseUserConcurrency(first)
	require.NoError(t, <-result)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	third.Request = third.Request.WithContext(ctx)
	go func() { result <- WaitForUserConcurrency(third, 41) }()
	require.Eventually(t, func() bool { return userWaiters.count(41) == 1 }, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	assert.Zero(t, userWaiters.count(41))
	_, err := model.UpdateUserConcurrency(41, common.GetPointer(2), nil)
	require.NoError(t, err)
	require.NoError(t, AcquireUserConcurrency(first, 41), "配置提交后立即生效")
}

func (q *capacityQueue) count(id int) int {
	q.Lock()
	defer q.Unlock()
	return len(q.waiters[id])
}

func TestCapacityQueueBoundAndTimeout(t *testing.T) {
	q := capacityQueue{limit: 1}
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	blocked := func() bool { return false }
	go func() { done <- q.wait(ctx, []int{1}, time.Second, blocked) }()
	require.Eventually(t, func() bool { return q.count(1) == 1 }, time.Second, time.Millisecond)
	require.ErrorIs(t, q.wait(t.Context(), []int{1}, time.Second, blocked), errQueueFull)
	require.ErrorIs(t, q.wait(t.Context(), []int{2}, time.Millisecond, blocked), context.DeadlineExceeded)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	assert.Zero(t, q.count(1))
}

func TestDetachedSubmissionRetainsConcurrencyAfterClientDisconnect(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		name := "memory"
		if useRedis {
			name = "redis"
		}
		t.Run(name, func(t *testing.T) {
			db, _ := setupUserCapacity(t, useRedis)
			require.NoError(t, db.Create(&model.User{Id: 41, Username: "limited", MaxConcurrency: common.GetPointer(1)}).Error)
			first := newCapacityRequest(t, 41)
			clientContext, disconnect := context.WithCancel(context.Background())
			defer disconnect()
			first.Request = first.Request.WithContext(clientContext)
			require.NoError(t, AcquireUserConcurrency(first, 41))
			channel := &model.Channel{Id: 712, Setting: common.GetPointer(`{"max_concurrency":1}`)}
			accepted, err := AcquireChannelCapacity(first, channel)
			require.NoError(t, err)
			require.True(t, accepted)
			var leaseToken string
			if useRedis {
				leaseTokens, tokenErr := common.RDB.ZRange(context.Background(), sharedConcurrencyUserKey("41"), 0, -1).Result()
				require.NoError(t, tokenErr)
				require.Len(t, leaseTokens, 1)
				leaseToken = leaseTokens[0]
			}
			submission, finish := context.WithTimeout(context.WithoutCancel(clientContext), time.Minute)
			defer finish()
			prepareRequestCapacityTransfer(first, channelLeaseKey)
			prepareRequestCapacityTransfer(first, userConcurrencyLeaseKey)
			disconnect()
			original, err := DetachRequestConcurrency(first, submission)
			require.NoError(t, err)
			if useRedis {
				leaseTokens, tokenErr := common.RDB.ZRange(context.Background(), sharedConcurrencyUserKey("41"), 0, -1).Result()
				require.NoError(t, tokenErr)
				require.Equal(t, []string{leaseToken}, leaseTokens, "异步提交应转移原租约，不能释放后重新申请")
			}
			accepted, err = AcquireChannelCapacity(newCapacityRequest(t, 42), channel)
			require.NoError(t, err)
			require.False(t, accepted, "提交阶段必须持续占用预选渠道名额")
			accepted, err = AcquireChannelCapacity(first, channel)
			require.NoError(t, err)
			require.True(t, accepted)
			assert.ErrorIs(t, original.Context().Err(), context.Canceled)
			assert.NoError(t, first.Request.Context().Err())
			assert.ErrorIs(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41), ErrUserConcurrencyLimit)
			ReleaseChannelCapacity(first)
			assert.NoError(t, first.Request.Context().Err(), "渠道重试不能提前释放用户租约")
			ReleaseUserConcurrency(first)
			require.NoError(t, AcquireUserConcurrency(newCapacityRequest(t, 41), 41))
		})
	}
}

func TestDetachedSubmissionObservesOriginalClient(t *testing.T) {
	setupUserCapacity(t, true)
	request := newCapacityRequest(t, 41)
	client, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	request.Request = request.Request.WithContext(client)
	require.NoError(t, AcquireUserConcurrency(request, 41))
	channel := &model.Channel{Id: 712, Setting: common.GetPointer(`{"max_concurrency":1}`)}
	ok, err := AcquireChannelCapacity(request, channel)
	require.NoError(t, err)
	require.True(t, ok)

	submission, finish := context.WithTimeout(context.WithoutCancel(client), time.Minute)
	defer finish()
	original, err := DetachRequestConcurrency(request, submission)
	require.NoError(t, err)
	require.NoError(t, original.Context().Err(), "租约交接不能让观察阶段误认为客户端断开")
	disconnect()
	assert.ErrorIs(t, original.Context().Err(), context.Canceled)
	assert.NoError(t, request.Request.Context().Err())
	finish()
	assert.ErrorIs(t, request.Request.Context().Err(), context.Canceled)
}

func TestDetachedSubmissionWithoutLeases(t *testing.T) {
	request := newCapacityRequest(t, 41)
	client, disconnect := context.WithCancel(t.Context())
	request.Request = request.Request.WithContext(client)
	submission, finish := context.WithTimeout(context.WithoutCancel(client), time.Minute)
	defer finish()
	original, err := DetachRequestConcurrency(request, submission)
	require.NoError(t, err)
	disconnect()
	assert.ErrorIs(t, original.Context().Err(), context.Canceled)
	assert.NoError(t, request.Request.Context().Err())
	finish()
	assert.ErrorIs(t, request.Request.Context().Err(), context.Canceled)
}

func TestUserConcurrencyFollowsClientCancellation(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		name := "memory"
		if useRedis {
			name = "redis"
		}
		t.Run(name, func(t *testing.T) {
			db, _ := setupUserCapacity(t, useRedis)
			require.NoError(t, db.Create(&model.User{Id: 41, Username: "limited", MaxConcurrency: common.GetPointer(1)}).Error)
			request := newCapacityRequest(t, 41)
			clientContext, disconnect := context.WithCancel(context.Background())
			request.Request = request.Request.WithContext(clientContext)
			require.NoError(t, AcquireUserConcurrency(request, 41))
			disconnect()
			candidate := newCapacityRequest(t, 41)
			require.Eventually(t, func() bool {
				return AcquireUserConcurrency(candidate, 41) == nil
			}, time.Second, 10*time.Millisecond)
		})
	}
}
