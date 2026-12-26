package model

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPurgeDatabaseLogsFailure(t *testing.T) {
	db := useMaintenanceDatabase(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&SystemTask{}, &Log{}, &AuditLog{}))
	require.NoError(t, db.Create(&Log{Type: LogTypeConsume}).Error)
	require.NoError(t, db.Create(&AuditLog{EventId: "prior"}).Error)

	// 在最后一张日志表触发真实写入错误，验证同一事务内的删除会回滚。
	require.NoError(t, db.Exec("CREATE TRIGGER block_cleanup BEFORE DELETE ON audit_logs BEGIN SELECT RAISE(ABORT, 'blocked'); END").Error)
	require.ErrorContains(t, PurgeDatabaseLogs(t.Context()), "audit_logs")
	require.NoError(t, db.First(&Log{}).Error)
	require.NoError(t, db.First(&AuditLog{}).Error)

	// 在 WAL 上保留旧的读取快照，清空成功但无法截短 WAL 时必须报告优化失败。
	require.NoError(t, db.Exec("DROP TRIGGER block_cleanup").Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	reader, err := sqlDB.Conn(t.Context())
	require.NoError(t, err)
	defer reader.Close()
	_, err = reader.ExecContext(t.Context(), "BEGIN DEFERRED")
	require.NoError(t, err)
	defer reader.ExecContext(t.Context(), "ROLLBACK")
	var count int64
	require.NoError(t, reader.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM logs").Scan(&count))
	require.EqualValues(t, 1, count)
	require.NoError(t, db.Exec("PRAGMA busy_timeout=0").Error)
	require.ErrorContains(t, PurgeDatabaseLogs(t.Context()), "optimize main database")
	require.NoError(t, db.Model(&Log{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestPurgeDatabaseLogsMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useMaintenanceDatabase(t, dialect)
			require.NoError(t, db.AutoMigrate(&User{}, &Channel{}, &TopUp{}, &Task{}, &Option{}, &SystemTask{}, &QuotaData{}, &PerfMetric{}, &Log{}, &AuditLog{}))
			require.NoError(t, db.Create(&User{Id: 1, Username: "retained", Quota: 123, UsedQuota: 45, RequestCount: 3}).Error)
			require.NoError(t, db.Create(&Channel{Name: "upstream", BaseURL: common.GetPointer("https://example.org")}).Error)
			require.NoError(t, db.Create(&TopUp{TradeNo: "order-1", Amount: 20}).Error)
			require.NoError(t, db.Create(&Task{TaskID: "business-task"}).Error)
			require.NoError(t, db.Create(&Option{Key: "site", Value: "preserved"}).Error)
			var taskBytes int64
			if dialect == "postgres" {
				// 在保留的最新任务之前制造空页，普通 VACUUM 不能归还表中间的空页。
				require.NoError(t, db.Exec(`INSERT INTO system_tasks (task_id, type, status, updated_at, result)
					SELECT 'old-' || n, ?, ?, 1, repeat('x', 1024) FROM generate_series(1, 512) AS n`,
					SystemTaskTypeChannelTest, SystemTaskStatusSucceeded).Error)
				require.NoError(t, db.Raw("SELECT pg_relation_size('system_tasks')").Scan(&taskBytes).Error)
			}
			require.NoError(t, db.Create(&[]SystemTask{
				{TaskID: "old", Type: SystemTaskTypeChannelTest, Status: SystemTaskStatusFailed},
				{TaskID: "latest", Type: SystemTaskTypeChannelTest, Status: SystemTaskStatusSucceeded},
				{TaskID: "active", Type: SystemTaskTypeLogCleanup, Status: SystemTaskStatusRunning},
			}).Error)
			// 同一小时的已入库和待写用量应在清理后正常合并，供仪表盘和排行榜共用。
			require.NoError(t, db.Create(&QuotaData{
				UserID: 1, Username: "retained", ModelName: "chat", CreatedAt: 3600,
				Count: 2, Quota: 30, TokenUsed: 40,
			}).Error)
			require.NoError(t, db.Create(&PerfMetric{ModelName: "chat", BucketTs: 3600, RequestCount: 3}).Error)
			previous := CacheQuotaData
			CacheQuotaData = make(map[string]*QuotaData)
			t.Cleanup(func() { CacheQuotaData = previous })
			LogQuotaData(QuotaDataLogParams{
				UserID: 1, Username: "retained", ModelName: "chat", CreatedAt: 3601,
				Quota: 15, TokenUsed: 20,
			})
			require.NoError(t, db.Create(&AuditLog{EventId: "history", Action: "login"}).Error)
			require.NoError(t, db.Create(&Log{Type: LogTypeConsume, Content: strings.Repeat("x", 32000)}).Error)
			var before int64
			path, _, _ := strings.Cut(common.SQLitePath, "?")
			if dialect == "sqlite" {
				require.NoError(t, db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error)
				info, err := os.Stat(path)
				require.NoError(t, err)
				before = info.Size()
			}
			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			require.ErrorIs(t, PurgeDatabaseLogs(cancelled), context.Canceled)
			require.NotEmpty(t, CacheQuotaData)
			require.NoError(t, PurgeDatabaseLogs(t.Context()))
			saveQuotaDataCache(t.Context())
			for _, table := range []string{"logs", "audit_logs"} {
				var count int64
				require.NoError(t, db.Table(table).Count(&count).Error)
				assert.Zero(t, count, table)
			}
			if dialect == "sqlite" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				t.Logf("SQLite file size: %d -> %d bytes", before, info.Size())
				assert.Less(t, info.Size(), before)
			} else if dialect == "postgres" {
				var after int64
				require.NoError(t, db.Raw("SELECT pg_relation_size('system_tasks')").Scan(&after).Error)
				t.Logf("PostgreSQL system_tasks file size: %d -> %d bytes", taskBytes, after)
				assert.Less(t, after, taskBytes)
			}
			require.NoError(t, PurgeDatabaseLogs(t.Context()))
			var user User
			require.NoError(t, db.First(&user).Error)
			assert.Equal(t, "retained", user.Username)
			assert.Equal(t, 123, user.Quota)
			assert.Equal(t, 45, user.UsedQuota)
			assert.Equal(t, 3, user.RequestCount)
			usage, err := GetQuotaDataByUserId(user.Id, 0, 24*3600)
			require.NoError(t, err)
			require.Len(t, usage, 1)
			assert.Equal(t, user.UsedQuota, usage[0].Quota)
			assert.Equal(t, user.RequestCount, usage[0].Count)
			ranking, err := GetRankingQuotaTotals(0, 24*3600)
			require.NoError(t, err)
			assert.Equal(t, []RankingQuotaTotal{{ModelName: "chat", TotalTokens: 60}}, ranking)
			metrics, err := GetPerfMetrics("chat", "", 0, 24*3600)
			require.NoError(t, err)
			require.Len(t, metrics, 1)
			assert.EqualValues(t, 3, metrics[0].RequestCount)
			var channel Channel
			require.NoError(t, db.First(&channel).Error)
			assert.Equal(t, "https://example.org", channel.GetBaseURL())
			require.NoError(t, db.Where("trade_no = ? AND amount = ?", "order-1", 20).First(&TopUp{}).Error)
			require.NoError(t, db.Where("task_id = ?", "business-task").First(&Task{}).Error)
			require.NoError(t, db.Where("value = ?", "preserved").First(&Option{}).Error)
			var tasks []string
			require.NoError(t, db.Model(&SystemTask{}).Pluck("task_id", &tasks).Error)
			assert.ElementsMatch(t, []string{"active", "latest"}, tasks)
			require.NoError(t, db.Create(&Log{Type: LogTypeError}).Error)

			// 切换到独立日志库后，主库也可能留有旧的日志和审计记录。
			logs := useMaintenanceDatabase(t, dialect)
			DB, LOG_DB = db, logs
			require.NoError(t, logs.AutoMigrate(&Log{}, &AuditLog{}))
			require.NoError(t, logs.Create(&Log{Type: LogTypeLogin}).Error)
			require.NoError(t, logs.Create(&AuditLog{EventId: "new"}).Error)
			require.NoError(t, db.Create(&AuditLog{EventId: "old"}).Error)
			require.NoError(t, PurgeDatabaseLogs(t.Context()))
			for _, source := range []*gorm.DB{db, logs} {
				for _, table := range []string{"logs", "audit_logs"} {
					var count int64
					require.NoError(t, source.Table(table).Count(&count).Error)
					assert.Zero(t, count, table)
				}
			}

			// 从部署之初就分库时主库没有审计表，日志库也可能使用不同方言。
			separate := useMaintenanceDatabase(t, "sqlite")
			require.NoError(t, separate.AutoMigrate(&Log{}, &AuditLog{}, &QuotaData{}))
			require.NoError(t, separate.Create(&Log{Type: LogTypeConsume}).Error)
			require.NoError(t, separate.Create(&AuditLog{EventId: "separate"}).Error)
			require.NoError(t, separate.Create(&QuotaData{Count: 2}).Error)
			DB, LOG_DB = db, separate
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseTypeSQLite)
			initCol()
			require.NoError(t, db.Migrator().DropTable(&AuditLog{}))
			require.NoError(t, db.Create(&Log{Type: LogTypeSystem}).Error)
			require.NoError(t, PurgeDatabaseLogs(t.Context()))
			var count int64
			require.NoError(t, db.Model(&Log{}).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, separate.Model(&Log{}).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, separate.Model(&AuditLog{}).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, separate.Where("count = ?", 2).First(&QuotaData{}).Error)
		})
	}
}
