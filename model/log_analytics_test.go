package model

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestSQLiteConcurrentConsumeLogs(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&Log{}))
	previous, enabled := LOG_DB, common.BatchUpdateEnabled
	LOG_DB, common.BatchUpdateEnabled = db, true
	t.Cleanup(func() { LOG_DB, common.BatchUpdateEnabled = previous, enabled })
	const count = 65
	var wg sync.WaitGroup
	records := make([]Log, count)
	errs := make([]error, count)
	for i := range records {
		records[i] = Log{Type: LogTypeConsume, UserId: i + 1}
		wg.Go(func() { errs[i] = createLog(&records[i]) })
	}
	wg.Wait()
	for i, record := range records {
		require.NoError(t, errs[i])
		require.Positive(t, record.Id)
		var persisted Log
		require.NoError(t, db.First(&persisted, record.Id).Error)
		assert.Equal(t, i+1, persisted.UserId)
		require.NotEmpty(t, persisted.RequestId)
		assert.Equal(t, record.RequestId, persisted.RequestId)
	}
	require.NoError(t, db.Migrator().DropTable(&Log{}))
	require.Error(t, createLog(&Log{Type: LogTypeConsume}))
}

func TestLogAnalyticsAndChannelAdmissionDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "analytics_admission_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			oldDB, oldLogDB := DB, LOG_DB
			oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(&Log{}, &Ability{}, &Channel{}))
				DB, LOG_DB = oldDB, oldLogDB
				common.SetDatabaseTypes(oldMain, oldLog)
				initCol()
				assert.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&Log{}, &Channel{}, &Ability{}))
			versionSQL := "SELECT version()"
			if dialect == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("database version: %s", version)
			logs := []Log{
				{UserId: 1, RequestId: "retry", Type: LogTypeError, ChannelId: 10, Group: "public", CreatedAt: 100},
				{UserId: 1, RequestId: "retry", Type: LogTypeConsume, ChannelId: 20, Group: "public", CreatedAt: 101, PromptTokens: 100, Other: `{"cache_tokens":40}`},
				{UserId: 1, RequestId: "retry", Type: LogTypeError, ChannelId: 20, Group: "public", CreatedAt: 102},
				{UserId: 2, RequestId: "retry", Type: LogTypeConsume, ChannelId: 20, Group: "private", CreatedAt: 100, PromptTokens: 10, Other: `{"usage_semantic":"anthropic","cache_tokens":60,"cache_write_tokens":30}`},
				{UserId: 1, RequestId: "explicit", Type: LogTypeConsume, ChannelId: 20, Group: "public", CreatedAt: 100, PromptTokens: 10, Other: `{"usage_semantic":"anthropic","input_tokens_total":200,"cache_tokens":100,"cache_write_tokens":30}`},
				{UserId: 1, Type: LogTypeError, ChannelId: 10, Group: "public", CreatedAt: 100},
				{UserId: 1, Type: LogTypeError, ChannelId: 10, Group: "public", CreatedAt: 100},
				{UserId: 1, Type: LogTypeTopup, CreatedAt: 100},
				{UserId: 1, Type: LogTypeConsume, CreatedAt: 1},
			}
			require.NoError(t, db.Create(&logs).Error)
			query := LogAnalyticsQuery{Start: 90, End: 110, ByChannel: true}
			result, err := QueryLogAnalytics(context.Background(), query)
			require.NoError(t, err)
			assert.Equal(t, LogAnalyticsRow{Requests: 5, Successful: 3, Failed: 2, SuccessRate: 60, InputTokens: 400, CachedTokens: 200, CacheRate: 50}, result.Total)
			require.Len(t, result.Rows, 2)
			assert.Equal(t, int64(3), result.Rows[0].Failed)
			assert.Equal(t, int64(3), result.Rows[1].Successful)
			encoded, err := common.Marshal(result)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "channel_id")
			assert.NotContains(t, string(encoded), "channel_name")
			query.UserID, query.ByChannel = 1, false
			result, err = QueryLogAnalytics(context.Background(), query)
			require.NoError(t, err)
			assert.Equal(t, int64(4), result.Total.Requests)
			assert.Equal(t, int64(300), result.Total.InputTokens)
			assert.Equal(t, int64(140), result.Total.CachedTokens)
			query.UserID, query.Groups = 0, []string{"private"}
			result, err = QueryLogAnalytics(context.Background(), query)
			require.NoError(t, err)
			assert.Equal(t, int64(1), result.Total.Requests)
			assert.Equal(t, float64(60), result.Total.CacheRate)
			query.Groups = []string{}
			result, err = QueryLogAnalytics(context.Background(), query)
			require.NoError(t, err)
			assert.Empty(t, result.Rows)
			assert.Zero(t, result.Total.Requests)

			channels := []Channel{
				{Id: 10, Key: "test", Priority: common.GetPointer(int64(300))},
				{Id: 20, Key: "test", Priority: common.GetPointer(int64(200))},
				{Id: 30, Key: "test", Priority: common.GetPointer(int64(100))},
			}
			require.NoError(t, db.Create(&channels).Error)
			for i, channel := range channels {
				require.NoError(t, db.Create(&Ability{ChannelId: channel.Id, Model: "test-model", Group: "public", Enabled: true, Priority: channel.Priority, Weight: uint(i + 1)}).Error)
			}
			var attempted []int
			chosen, err := GetChannel("public", "test-model", 0, nil, func(channel *Channel) (bool, error) {
				attempted = append(attempted, channel.Id)
				return channel.Id == 30, nil
			})
			require.NoError(t, err)
			require.NotNil(t, chosen)
			assert.Equal(t, 30, chosen.Id)
			assert.Equal(t, []int{10, 20, 30}, attempted)
			chosen, err = GetChannel("public", "test-model", 1, nil)
			require.NoError(t, err)
			require.NotNil(t, chosen)
			assert.Equal(t, 20, chosen.Id)
			assert.Equal(t, 2, chosen.GetWeight())
			chosen, err = GetChannel("public", "test-model", 0, nil, func(*Channel) (bool, error) { return false, nil })
			require.NoError(t, err)
			assert.Nil(t, chosen)
			storeErr := errors.New("store unavailable")
			_, err = GetChannel("public", "test-model", 0, nil, func(*Channel) (bool, error) { return false, storeErr })
			assert.ErrorIs(t, err, storeErr)
		})
	}
}
