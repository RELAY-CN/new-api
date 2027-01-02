package model

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 各方言使用独立临时库，绝不在提供的 DSN 数据库里重排渠道。
func useMaintenanceDatabase(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	const envName = "TEST_MAINTENANCE_DATABASE"
	name := "channel_maintenance_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	var admin *gorm.DB
	switch dialect {
	case "sqlite":
		previousPath := common.SQLitePath
		t.Cleanup(func() { common.SQLitePath = previousPath })
		common.SQLitePath = filepath.Join(t.TempDir(), "matrix.db") + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_txlock=immediate"
		t.Setenv(envName, "local")
	case "mysql":
		dsn := os.Getenv("TEST_MYSQL_DSN")
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN not configured")
		}
		cfg, err := mysqldriver.ParseDSN(dsn)
		require.NoError(t, err)
		admin, err = gorm.Open(mysql.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, admin.Exec("CREATE DATABASE "+name+" CHARACTER SET utf8mb4").Error)
		cfg.DBName = name
		t.Setenv(envName, cfg.FormatDSN())
	case "postgres":
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN not configured")
		}
		var err error
		admin, err = gorm.Open(postgres.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, admin.Exec("CREATE DATABASE "+name).Error)
		parsed, err := url.Parse(dsn)
		require.NoError(t, err)
		require.Contains(t, []string{"postgres", "postgresql"}, parsed.Scheme, "matrix requires a PostgreSQL URL")
		parsed.Path = "/" + name
		t.Setenv(envName, parsed.String())
	default:
		t.Fatalf("unsupported database dialect %q", dialect)
	}
	if admin != nil {
		t.Cleanup(func() {
			connection, err := admin.DB()
			require.NoError(t, err)
			defer connection.Close()
			require.NoError(t, admin.Exec("DROP DATABASE "+name).Error)
		})
	}
	// 与启动时复用同一套方言、预处理和错误转换配置。
	db, dbType, err := chooseDB(envName, false)
	require.NoError(t, err)
	require.Equal(t, common.DatabaseType(dialect), dbType)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(4)
	oldDB, oldLog := DB, LOG_DB
	oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis := common.RedisEnabled
	oldOptions := common.OptionMap
	oldCapacity := operation_setting.GetConcurrencySetting().GlobalCapacity
	common.OptionMap = make(map[string]string)
	DB, LOG_DB, common.RedisEnabled = db, db, false
	common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
	initCol()
	t.Cleanup(func() {
		common.OptionMap = oldOptions
		operation_setting.GetConcurrencySetting().GlobalCapacity = oldCapacity
		DB, LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis
		common.SetDatabaseTypes(oldMain, oldLogType)
		initCol()
		require.NoError(t, sqlDB.Close())
	})
	var version string
	query := "SELECT version()"
	if dialect == "sqlite" {
		query = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(query).Scan(&version).Error)
	t.Logf("database version: %s", version)
	return db
}

func TestChannelIDMaintenanceDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useMaintenanceDatabase(t, dialect)
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "true")
			LOG_DB = db.Session(&gorm.Session{NewDB: true})
			blocked, err := PreviewChannelIDReorder(t.Context())
			require.NoError(t, err)
			assert.False(t, blocked.CanExecute)
			assert.NotEmpty(t, blocked.Blockers)
			assert.NotNil(t, blocked.Changes)
			assert.NotNil(t, blocked.Issues)
			LOG_DB = db
			models := []any{&Channel{}, &Ability{}, &Task{}, &Midjourney{}, &QuotaData{}, &Log{}, &AuditLog{}, &AuthFlow{}, &Option{}, &SystemTask{}, &SystemInstance{}}
			for range 2 {
				require.NoError(t, db.AutoMigrate(models...))
			}
			require.NoError(t, db.Create(&[]Channel{{Id: 2, Name: "first", Key: "first-key"}, {Id: 5, Name: "second", Key: "second-key"}}).Error)
			require.NoError(t, db.Create(&[]Ability{{ChannelId: 2, Group: "default", Model: "test"}, {ChannelId: 5, Group: "default", Model: "test"}}).Error)
			require.NoError(t, db.Create(&Task{TaskID: "retained-task", ChannelId: 5}).Error)
			require.NoError(t, db.Create(&Midjourney{ChannelId: 2, BillingChannelId: 5}).Error)
			require.NoError(t, db.Create(&QuotaData{ChannelID: 5}).Error)
			logs := make([]Log, 501)
			for i := range logs {
				logs[i] = Log{ChannelId: 5, Content: "retained", Other: `{"admin_info":{"use_channel":["2","5","1"],"channel_affinity":{"channel_id":5}}}`}
			}
			logs[0].ChannelId = 1
			require.NoError(t, db.CreateInBatches(&logs, 100).Error)
			auditJSON := `{"op":{"action":"channel.copy","params":{"id":5,"sourceId":2}},"audit_info":{"route":"/api/channel/:id","path":"/api/channel/5","params":{"id":"5"}}}`
			require.NoError(t, db.Table("audit_logs").Create(map[string]any{"event_id": "copy", "other": auditJSON, "content": "original audit text"}).Error)
			require.NoError(t, db.Create(&Option{Key: channelIDReorderOptionKey, Value: `{"channel_ids":[2,5]}`}).Error)
			for _, key := range []string{"monitor_setting.channel_test_targets", "monitor_setting.fingerprint_test_targets"} {
				require.NoError(t, db.Create(&Option{Key: key, Value: `[{"channel_id":5,"models":["alpha"]},{"channel_id":99,"models":[]}]`}).Error)
			}
			require.NoError(t, db.Create(&AuthFlow{TokenHash: "login", Purpose: AuthFlowPurposePluginLogin, Payload: `{"channel_id":5}`, ExpiresAt: time.Now().Add(time.Hour)}).Error)
			require.NoError(t, db.Create(&AuthFlow{TokenHash: "proof", Purpose: AuthFlowPurposeSecurityProof, Payload: `{}`, ExpiresAt: time.Now().Add(time.Hour)}).Error)
			require.NoError(t, db.Create(&AuthFlow{TokenHash: "unrelated", Purpose: AuthFlowPurposeOAuth, Payload: `{"channel_id":9000}`, ExpiresAt: time.Now().Add(time.Hour)}).Error)

			require.NoError(t, db.Model(&Log{}).Where("id = ?", logs[0].Id).Update("other", "{").Error)
			_, err = ReorderChannelIDs()
			require.Error(t, err)
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "false")
			require.NoError(t, CheckChannelIDMaintenanceBarrier(), "回滚不能阻止普通节点启动")
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "true")
			require.NoError(t, db.Model(&Log{}).Where("id = ?", logs[0].Id).Update("other", logs[0].Other).Error)
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = PreviewChannelIDReorder(canceled)
			require.ErrorIs(t, err, context.Canceled)
			preview, err := PreviewChannelIDReorder(t.Context())
			require.NoError(t, err)
			require.True(t, preview.CanExecute, "%+v", preview)
			assert.Equal(t, 2, preview.ChannelCount)
			assert.ElementsMatch(t, []ChannelIDReorderChange{{2, 1}, {5, 2}, {1, -1}}, preview.Changes)
			result, err := ReorderChannelIDs()
			require.NoError(t, err)
			require.True(t, result.SequenceReset, result.SequenceError)
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "false")
			require.Error(t, CheckChannelIDMaintenanceBarrier(), "清理缓存前禁止普通节点启动")
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "true")
			var channels []Channel
			require.NoError(t, db.Order("id").Find(&channels).Error)
			require.Len(t, channels, 2)
			assert.Equal(t, 1, channels[0].Id)
			assert.Equal(t, "first-key", channels[0].Key)
			assert.Equal(t, 2, channels[1].Id)
			assert.Equal(t, "second-key", channels[1].Key)
			for _, key := range []string{"monitor_setting.channel_test_targets", "monitor_setting.fingerprint_test_targets"} {
				var option Option
				require.NoError(t, db.Where(map[string]any{"key": key}).First(&option).Error)
				assert.JSONEq(t, `[{"channel_id":2,"models":["alpha"]}]`, option.Value)
			}
			var ids []int
			require.NoError(t, db.Model(&Ability{}).Order("channel_id").Pluck("channel_id", &ids).Error)
			assert.Equal(t, []int{1, 2}, ids)
			for _, column := range []struct {
				table, field string
				want         int
			}{{"tasks", "channel_id", 2}, {"midjourneys", "channel_id", 1}, {"midjourneys", "billing_channel_id", 2}, {"quota_data", "channel_id", 2}} {
				var actual int
				require.NoError(t, db.Table(column.table).Select(column.field).Scan(&actual).Error)
				assert.Equal(t, column.want, actual)
			}
			var migrated []Log
			require.NoError(t, db.Order("id").Find(&migrated).Error)
			require.Len(t, migrated, 501)
			assert.Equal(t, -1, migrated[0].ChannelId)
			assert.Equal(t, 2, migrated[500].ChannelId)
			assert.JSONEq(t, `{"admin_info":{"use_channel":["1","2","-1"],"channel_affinity":{"channel_id":2}}}`, migrated[500].Other)
			var other string
			require.NoError(t, db.Table("audit_logs").Select("other").Scan(&other).Error)
			assert.JSONEq(t, `{"op":{"action":"channel.copy","params":{"id":2,"sourceId":1}},"audit_info":{"route":"/api/channel/:id","path":"/api/channel/2","params":{"id":"2"}}}`, other)
			var flows []AuthFlow
			require.NoError(t, db.Order("id").Find(&flows).Error)
			require.Len(t, flows, 2)
			assert.JSONEq(t, `{"channel_id":2}`, flows[0].Payload)
			assert.JSONEq(t, `{"channel_id":9000}`, flows[1].Payload)
			second, err := ReorderChannelIDs()
			require.NoError(t, err)
			assert.Empty(t, second.Changes)
			require.True(t, second.SequenceReset)
			next := Channel{Name: "next"}
			require.NoError(t, db.Create(&next).Error)
			assert.Equal(t, 3, next.Id)
			require.NoError(t, FinishChannelIDMaintenance())
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "false")
			require.NoError(t, RegisterChannelIDWriter())
			t.Setenv("CHANNEL_ID_MAINTENANCE_MODE", "true")
			_, err = ReorderChannelIDs()
			assert.ErrorIs(t, err, ErrChannelIDReorderBlocked)
		})
	}
}

func TestConcurrencyConfigurationDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useMaintenanceDatabase(t, dialect)
			require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &SystemTask{}))
			// 旧用户结构缺少两个并发列，升级不能改变账户/索引或显式零值的语义。
			require.NoError(t, db.Migrator().DropColumn(&User{}, "MaxConcurrency"))
			require.NoError(t, db.Migrator().DropColumn(&User{}, "ReservedConcurrency"))
			require.NoError(t, db.Table("users").Create(map[string]any{"id": 11, "username": "legacy", "password": "preserved", "status": 1}).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&User{}))
			}
			var legacy User
			require.NoError(t, db.First(&legacy, 11).Error)
			assert.Equal(t, "preserved", legacy.Password)
			require.NotNil(t, legacy.MaxConcurrency)
			require.NotNil(t, legacy.ReservedConcurrency)
			assert.Zero(t, *legacy.MaxConcurrency)
			assert.Zero(t, *legacy.ReservedConcurrency)
			assert.Error(t, db.Create(&User{Username: "legacy"}).Error, "用户名唯一性保留")
			require.NoError(t, db.Create(&User{Id: 12, Username: "second"}).Error)
			require.NoError(t, UpdateOption(operation_setting.GlobalConcurrencyCapacityOptionKey, "3"))
			start := make(chan struct{})
			errs := make(chan error, 2)
			var workers sync.WaitGroup
			for _, id := range []int{11, 12} {
				workers.Go(func() {
					<-start
					_, err := UpdateUserConcurrency(id, common.GetPointer(3), common.GetPointer(2))
					errs <- err
				})
			}
			close(start)
			workers.Wait()
			close(errs)
			successes := 0
			for err := range errs {
				if err == nil {
					successes++
				} else {
					assert.Contains(t, err.Error(), "Reserved concurrency exceeds global capacity")
				}
			}
			assert.Equal(t, 1, successes, "两个管理员不能同时从零超额分配")
			snapshot, err := LoadConcurrencyConfig()
			require.NoError(t, err)
			assert.Equal(t, 3, snapshot.Capacity)
			total := 0
			for _, user := range snapshot.Users {
				total += user.Reserved
			}
			assert.Equal(t, 2, total)
			assert.Error(t, UpdateOptionsBulk(map[string]string{"ServerAddress": "https://example.test", operation_setting.GlobalConcurrencyCapacityOptionKey: "1"}), "混合批量配置同样保护保底总量")
			snapshotAfter, err := LoadConcurrencyConfig()
			require.NoError(t, err)
			assert.Equal(t, snapshot.Revision, snapshotAfter.Revision)
			assert.Equal(t, 3, snapshotAfter.Capacity)
			invalid := User{Username: "invalid", Password: "test-password", ReservedConcurrency: common.GetPointer(4)}
			assert.Error(t, invalid.Insert(0))
			var count int64
			require.NoError(t, db.Model(&User{}).Where("username = ?", "invalid").Count(&count).Error)
			assert.Zero(t, count)
			t.Logf("concurrency migration and serialized reservations verified: %s", fmt.Sprint(snapshot.Revision))
		})
	}
}
