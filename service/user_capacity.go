package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var ErrUserConcurrencyLimit = errors.New("user concurrency limit reached")
var ErrUserConcurrencyStore = errors.New("user concurrency store unavailable")

const userConcurrencyLeaseKey = "user_concurrency_lease"

const (
	sharedConcurrencyGlobalKey                       = "request:concurrency:{pool}"
	sharedConcurrencyOwnersKey                       = "request:concurrency:owners:{pool}"
	sharedConcurrencyActiveKey                       = "request:concurrency:active:{pool}"
	sharedConcurrencyReservationsKey                 = "request:concurrency:reservations:{pool}"
	sharedConcurrencyConfigKey                       = "request:concurrency:config:{pool}"
	sharedConcurrencyLimitsKey                       = "request:concurrency:limits:{pool}"
	sharedConcurrencyUserKeyPrefix                   = "request:concurrency:user:{pool}:"
	userConcurrencyLimitErrorCode    types.ErrorCode = "user_concurrency_limit"
	userConcurrencyStoreErrorCode    types.ErrorCode = "user_concurrency_store_unavailable"
)

var globalConcurrencyState = struct {
	sync.Mutex
	active         int
	users          map[string]int
	reservations   map[string]int
	limits         map[string]int
	capacity       int
	revision       int64
	unusedReserved int
	generation     uint64
	db             *gorm.DB
}{
	users:        make(map[string]int),
	reservations: make(map[string]int),
	limits:       make(map[string]int),
}

// Redis 使用同一 hash tag，把共享池、用户租约和统计哈希放在同一个 slot，
// 这样 Lua 脚本可以在 Redis Cluster 中保持原子性。
var acquireSharedConcurrencyLease = redis.NewScript(`
if not redis.call('HGET', KEYS[6], 'revision') then return -1 end
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
for _, token in ipairs(expired) do
  local expiredOwner = redis.call('HGET', KEYS[3], token)
  if expiredOwner then
    redis.call('ZREM', 'request:concurrency:user:{pool}:' .. expiredOwner, token)
    local count = redis.call('HINCRBY', KEYS[4], expiredOwner, -1)
    if count <= 0 then redis.call('HDEL', KEYS[4], expiredOwner) end
    redis.call('HDEL', KEYS[3], token)
  end
  redis.call('ZREM', KEYS[1], token)
end

-- The auxiliary hashes do not have the sorted set's member-level expiry. If
-- the sorted set expired while the process was down, discard stale counters
-- before using them for admission decisions.
if redis.call('ZCARD', KEYS[1]) == 0 then
  redis.call('DEL', KEYS[3], KEYS[4])
end

local owner = ARGV[2]
local userLimit = tonumber(redis.call('HGET', KEYS[7], owner) or '0')
local reserved = tonumber(redis.call('HGET', KEYS[5], owner) or '0')
local capacity = tonumber(redis.call('HGET', KEYS[6], 'capacity') or '0')
local ttl = tonumber(ARGV[3])

local active = redis.call('ZCARD', KEYS[1])
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
local userActive = redis.call('ZCARD', KEYS[2])
if userLimit > 0 and userActive >= userLimit then return 0 end
if capacity > 0 and active >= capacity then return 0 end

local unmetOther = 0
local reservations = redis.call('HGETALL', KEYS[5])
for i = 1, #reservations, 2 do
  local reservationOwner = reservations[i]
  if reservationOwner ~= owner then
    local reservation = tonumber(reservations[i + 1]) or 0
    local current = tonumber(redis.call('HGET', KEYS[4], reservationOwner) or '0')
    if reservation > current then unmetOther = unmetOther + reservation - current end
  end
end
if capacity > 0 and active >= capacity - unmetOther and userActive >= reserved then return 0 end

local token = ARGV[1]
local expires = now + ttl
redis.call('ZADD', KEYS[1], expires, token)
redis.call('ZADD', KEYS[2], expires, token)
redis.call('HSET', KEYS[3], token, owner)
redis.call('HINCRBY', KEYS[4], owner, 1)
redis.call('PEXPIRE', KEYS[1], ttl)
redis.call('PEXPIRE', KEYS[2], ttl)
redis.call('PEXPIRE', KEYS[3], ttl)
redis.call('PEXPIRE', KEYS[4], ttl)
return 1`)

var renewSharedConcurrencyLease = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
for _, token in ipairs(expired) do
  local expiredOwner = redis.call('HGET', KEYS[3], token)
  if expiredOwner then
    redis.call('ZREM', 'request:concurrency:user:{pool}:' .. expiredOwner, token)
    local count = redis.call('HINCRBY', KEYS[4], expiredOwner, -1)
    if count <= 0 then redis.call('HDEL', KEYS[4], expiredOwner) end
    redis.call('HDEL', KEYS[3], token)
  end
  redis.call('ZREM', KEYS[1], token)
end
if not redis.call('ZSCORE', KEYS[1], ARGV[1]) then return 0 end
if redis.call('HGET', KEYS[3], ARGV[1]) ~= ARGV[2] then return 0 end
local expires = now + tonumber(ARGV[3])
redis.call('ZADD', KEYS[1], expires, ARGV[1])
redis.call('ZADD', KEYS[2], expires, ARGV[1])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
redis.call('PEXPIRE', KEYS[2], ARGV[3])
redis.call('PEXPIRE', KEYS[3], ARGV[3])
redis.call('PEXPIRE', KEYS[4], ARGV[3])
return 1`)

var releaseSharedConcurrencyLease = redis.NewScript(`
local owner = redis.call('HGET', KEYS[3], ARGV[1])
if not owner then return 0 end
redis.call('ZREM', KEYS[1], ARGV[1])
redis.call('ZREM', KEYS[2], ARGV[1])
redis.call('HDEL', KEYS[3], ARGV[1])
local count = redis.call('HINCRBY', KEYS[4], owner, -1)
if count <= 0 then redis.call('HDEL', KEYS[4], owner) end
return 1`)

func sharedConcurrencyUserKey(owner string) string {
	return sharedConcurrencyUserKeyPrefix + owner
}

func sharedConcurrencyKeys(owner string) []string {
	return []string{
		sharedConcurrencyGlobalKey,
		sharedConcurrencyUserKey(owner),
		sharedConcurrencyOwnersKey,
		sharedConcurrencyActiveKey,
		sharedConcurrencyReservationsKey,
		sharedConcurrencyConfigKey,
		sharedConcurrencyLimitsKey,
	}
}

// AcquireUserConcurrency 按最新持久化配置为用户在途请求占用名额。
func AcquireUserConcurrency(c *gin.Context, userID int) error {
	if userID <= 0 {
		return fmt.Errorf("%w: invalid user id for concurrency lease", ErrUserConcurrencyStore)
	}
	owner := strconv.Itoa(userID)
	// 认证快照可能早于管理员保存，只从版本化的共享配置读取限制。
	if err := ensureConcurrencyConfig(); err != nil {
		return fmt.Errorf("%w: %v", ErrUserConcurrencyStore, err)
	}
	var accepted bool
	var err error
	if common.RedisEnabled {
		accepted, err = acquireSharedUserCapacityRedis(c, owner)
	} else {
		accepted, err = acquireSharedUserCapacityLocal(c, owner)
	}
	if errors.Is(err, ErrRequestCapacityStore) {
		return fmt.Errorf("%w: %v", ErrUserConcurrencyStore, err)
	}
	if err != nil {
		return err
	}
	if !accepted {
		return ErrUserConcurrencyLimit
	}
	return nil
}

// ReleaseUserConcurrency 可重复调用，供普通请求和 WebSocket create 共用。
func ReleaseUserConcurrency(c *gin.Context) {
	releaseRequestCapacity(c, userConcurrencyLeaseKey)
}

// DetachRequestConcurrency 将已准入请求的名额转交给有时限的独立提交阶段。
// 观察阶段使用最外层的客户端上下文，不能被旧租约的取消动作中断。
func DetachRequestConcurrency(c *gin.Context, submission context.Context) (*http.Request, error) {
	channel := prepareRequestCapacityTransfer(c, channelLeaseKey)
	user := prepareRequestCapacityTransfer(c, userConcurrencyLeaseKey)
	clientRequest := c.Request
	if user != nil {
		clientRequest = clientRequest.WithContext(user.parent)
	} else if channel != nil {
		clientRequest = clientRequest.WithContext(channel.parent)
	}
	c.Request = clientRequest.Clone(submission)
	if user != nil && !transferRequestCapacityLease(c, user) {
		return clientRequest, ErrUserConcurrencyStore
	}
	if channel != nil && !transferRequestCapacityLease(c, channel) {
		return clientRequest, ErrChannelCapacityStore
	}
	return clientRequest, nil
}

func acquireSharedUserCapacityLocal(c *gin.Context, owner string) (bool, error) {
	if c.Request != nil && c.Request.Context().Err() != nil {
		return false, c.Request.Context().Err()
	}
	if value, exists := c.Get(userConcurrencyLeaseKey); exists {
		if lease, ok := value.(*requestCapacityLease); ok && lease.owner == owner && lease.requestKey == sharedConcurrencyGlobalKey {
			return true, nil
		}
	}
	releaseRequestCapacity(c, userConcurrencyLeaseKey)

	globalConcurrencyState.Lock()
	reserved := globalConcurrencyState.reservations[owner]
	userLimit := globalConcurrencyState.limits[owner]
	global := globalConcurrencyState.capacity
	userActive := globalConcurrencyState.users[owner]
	if (userLimit > 0 && userActive >= userLimit) || (global > 0 && globalConcurrencyState.active >= global) {
		globalConcurrencyState.Unlock()
		return false, nil
	}
	// 只有本用户保底已用完才检查公共池，未使用保底随租约增减，准入不扫描其他用户。
	if global > 0 && userActive >= reserved && globalConcurrencyState.active >= global-globalConcurrencyState.unusedReserved {
		globalConcurrencyState.Unlock()
		return false, nil
	}
	if userActive < reserved {
		globalConcurrencyState.unusedReserved--
	}
	globalConcurrencyState.active++
	globalConcurrencyState.users[owner] = userActive + 1
	globalConcurrencyState.Unlock()

	lease := &requestCapacityLease{owner: owner, requestKey: sharedConcurrencyGlobalKey}
	lease.stop = func() {
		globalConcurrencyState.Lock()
		defer globalConcurrencyState.Unlock()
		if globalConcurrencyState.active > 0 {
			globalConcurrencyState.active--
		}
		if globalConcurrencyState.users[owner] <= globalConcurrencyState.reservations[owner] {
			globalConcurrencyState.unusedReserved++
		}
		if count := globalConcurrencyState.users[owner] - 1; count > 0 {
			globalConcurrencyState.users[owner] = count
		} else {
			delete(globalConcurrencyState.users, owner)
		}
	}
	registerRequestCapacityLease(c, userConcurrencyLeaseKey, lease)
	return true, nil
}

func acquireSharedUserCapacityRedis(c *gin.Context, owner string) (bool, error) {
	if c.Request != nil && c.Request.Context().Err() != nil {
		return false, c.Request.Context().Err()
	}
	if value, exists := c.Get(userConcurrencyLeaseKey); exists {
		if lease, ok := value.(*requestCapacityLease); ok && lease.owner == owner && lease.requestKey == sharedConcurrencyGlobalKey {
			return true, nil
		}
	}
	releaseRequestCapacity(c, userConcurrencyLeaseKey)
	if common.RDB == nil {
		return false, ErrRequestCapacityStore
	}
	token := uuid.NewString()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	client := common.RDB
	accepted, err := acquireSharedConcurrencyLease.Run(ctx, client, sharedConcurrencyKeys(owner), token, owner, requestCapacityLeaseTTL.Milliseconds()).Int()
	cancel()
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrRequestCapacityStore, err)
	}
	if accepted == 0 {
		return false, nil
	}
	if accepted < 0 {
		return false, ErrRequestCapacityStore
	}

	lease := &requestCapacityLease{owner: owner, requestKey: sharedConcurrencyGlobalKey, parent: c.Request.Context()}
	requestCtx, cancelRequest := context.WithCancel(lease.parent)
	c.Request = c.Request.WithContext(requestCtx)
	done := make(chan struct{})
	lease.requestCtx = requestCtx
	lease.cancel = cancelRequest
	lease.done = done
	lease.stop = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := releaseSharedConcurrencyLease.Run(ctx, client, sharedConcurrencyKeys(owner), token).Err(); err != nil {
			common.SysError(fmt.Sprintf("release shared user concurrency lease: owner=%s error=%v", owner, err))
		}
	}
	startRequestCapacityLeaseRenewal(lease, func(ctx context.Context) (bool, error) {
		ok, err := renewSharedConcurrencyLease.Run(ctx, client, sharedConcurrencyKeys(owner), token, owner, requestCapacityLeaseTTL.Milliseconds()).Int()
		return ok == 1, err
	}, fmt.Sprintf("shared user owner=%s", owner))
	registerRequestCapacityLease(c, userConcurrencyLeaseKey, lease)
	return true, nil
}

var publishConcurrencyConfig = redis.NewScript(`
local current = tonumber(redis.call('HGET', KEYS[1], 'revision') or '0')
if current > tonumber(ARGV[1]) then return 0 end
redis.call('DEL', KEYS[2], KEYS[3])
for i = 3, #ARGV, 3 do
  if tonumber(ARGV[i+1]) > 0 then redis.call('HSET', KEYS[2], ARGV[i], ARGV[i+1]) end
  if tonumber(ARGV[i+2]) > 0 then redis.call('HSET', KEYS[3], ARGV[i], ARGV[i+2]) end
end
redis.call('HSET', KEYS[1], 'revision', ARGV[1], 'capacity', ARGV[2])
return 1`)

var concurrencyReload sync.Mutex

func localConfigCurrent(generation uint64) bool {
	globalConcurrencyState.Lock()
	defer globalConcurrencyState.Unlock()
	return globalConcurrencyState.db == model.DB && globalConcurrencyState.revision > 0 && globalConcurrencyState.generation == generation
}

// 单机仅在提交变更后重新加载，加载失败不更新代数，下次请求仍会尝试恢复。
func ensureConcurrencyConfig() error {
	if !common.RedisEnabled {
		if localConfigCurrent(model.ConcurrencyGeneration()) {
			return nil
		}
		return rebuildConcurrencyConfig(false)
	}
	revision, err := model.ConcurrencyRevision()
	if err != nil {
		return err
	}
	if common.RDB == nil {
		return ErrRequestCapacityStore
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cached, err := common.RDB.HGet(ctx, sharedConcurrencyConfigKey, "revision").Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	if err == nil && cached >= revision && cached > 0 {
		return nil
	}
	return RebuildUserConcurrencyReservations()
}

// RebuildUserConcurrencyReservations 从数据库重建共享池保底名额。
// Redis 重启或新节点启动后，保底配置仍以 users 表为准，不能依赖管理员再次保存。
func RebuildUserConcurrencyReservations() error {
	return rebuildConcurrencyConfig(true)
}

func rebuildConcurrencyConfig(force bool) error {
	concurrencyReload.Lock()
	defer concurrencyReload.Unlock()
	generation := model.ConcurrencyGeneration()
	if !force && localConfigCurrent(generation) {
		return nil
	}
	if model.DB == nil {
		return fmt.Errorf("main database is unavailable")
	}
	config, err := model.LoadConcurrencyConfig()
	if err != nil {
		return err
	}
	if !common.RedisEnabled {
		globalConcurrencyState.Lock()
		defer globalConcurrencyState.Unlock()
		if globalConcurrencyState.db == model.DB && config.Revision < globalConcurrencyState.revision {
			return nil
		}
		globalConcurrencyState.db, globalConcurrencyState.generation = model.DB, generation
		globalConcurrencyState.unusedReserved = 0
		globalConcurrencyState.reservations = make(map[string]int)
		globalConcurrencyState.limits = make(map[string]int)
		for _, user := range config.Users {
			owner := strconv.Itoa(user.ID)
			if user.Reserved > 0 {
				globalConcurrencyState.reservations[owner] = user.Reserved
				globalConcurrencyState.unusedReserved += max(0, user.Reserved-globalConcurrencyState.users[owner])
			}
			if user.Maximum > 0 {
				globalConcurrencyState.limits[owner] = user.Maximum
			}
		}
		globalConcurrencyState.capacity = config.Capacity
		globalConcurrencyState.revision = config.Revision
		return nil
	}
	if common.RDB == nil {
		return ErrRequestCapacityStore
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []any{config.Revision, config.Capacity}
	for _, user := range config.Users {
		args = append(args, user.ID, user.Reserved, user.Maximum)
	}
	return publishConcurrencyConfig.Run(ctx, common.RDB, []string{sharedConcurrencyConfigKey, sharedConcurrencyReservationsKey, sharedConcurrencyLimitsKey}, args...).Err()
}

type UserConcurrencyStatus struct {
	Current int `json:"current_concurrency"`
	Maximum int `json:"max_concurrency"`
}

// GetUserConcurrencyStatus 与准入共用同一份上限和租约。整页使用一次 Redis 脚本，只统计未过期的名额。
func GetUserConcurrencyStatus(ctx context.Context, ids []int) (map[int]UserConcurrencyStatus, error) {
	result := make(map[int]UserConcurrencyStatus, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	if err := ensureConcurrencyConfig(); err != nil {
		return nil, err
	}
	if !common.RedisEnabled {
		globalConcurrencyState.Lock()
		defer globalConcurrencyState.Unlock()
		for _, id := range ids {
			owner := strconv.Itoa(id)
			result[id] = UserConcurrencyStatus{Current: globalConcurrencyState.users[owner], Maximum: globalConcurrencyState.limits[owner]}
		}
		return result, nil
	}
	keys := []string{sharedConcurrencyLimitsKey}
	args := make([]any, len(ids))
	for i, id := range ids {
		keys = append(keys, sharedConcurrencyUserKey(strconv.Itoa(id)))
		args[i] = id
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	values, err := readUserConcurrency.Run(ctx, common.RDB, keys, args...).Int64Slice()
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		result[id] = UserConcurrencyStatus{Current: int(values[2*i]), Maximum: int(values[2*i+1])}
	}
	return result, nil
}

var readUserConcurrency = redis.NewScript(`
local t = redis.call('TIME')
local now = '(' .. (t[1] * 1000 + math.floor(t[2] / 1000))
local values = {}
for i, id in ipairs(ARGV) do
  values[#values+1] = redis.call('ZCOUNT', KEYS[i+1], now, '+inf')
  values[#values+1] = tonumber(redis.call('HGET', KEYS[1], id) or '0')
end
return values`)

// GetConcurrencyStatus 返回共享池当前的观测值，供管理页面展示。
func GetConcurrencyStatus() (active, capacity int, err error) {
	if err = ensureConcurrencyConfig(); err != nil {
		return
	}
	if !common.RedisEnabled {
		globalConcurrencyState.Lock()
		defer globalConcurrencyState.Unlock()
		return globalConcurrencyState.active, globalConcurrencyState.capacity, nil
	}
	if common.RDB == nil {
		return 0, capacity, ErrRequestCapacityStore
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t, err := common.RDB.Time(ctx).Result()
	if err != nil {
		return 0, capacity, err
	}
	capacity, err = common.RDB.HGet(ctx, sharedConcurrencyConfigKey, "capacity").Int()
	if err != nil {
		return
	}
	// 观测只读；过期清理必须由准入/续租 Lua 同时维护四份租约索引。
	count, err := common.RDB.ZCount(ctx, sharedConcurrencyGlobalKey, "("+strconv.FormatInt(t.UnixMilli(), 10), "+inf").Result()
	return int(count), capacity, err
}

// UserConcurrencyAPIError 统一普通请求与 WebSocket 的限流错误契约。
func UserConcurrencyAPIError(err error) *types.NewAPIError {
	if errors.Is(err, ErrUserConcurrencyLimit) {
		return types.NewErrorWithStatusCode(ErrUserConcurrencyLimit, userConcurrencyLimitErrorCode, http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(ErrUserConcurrencyStore, userConcurrencyStoreErrorCode, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}
