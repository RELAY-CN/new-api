package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TestLogPageDatabaseMatrix 使用独立测试库，验证页面与精确总数以及被省略的 COUNT。
func TestLogPageDatabaseMatrix(t *testing.T) {
	for _, dialect := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL} {
		t.Run(string(dialect), func(t *testing.T) {
			var driver gorm.Dialector = sqlite.Open(":memory:")
			if dialect != common.DatabaseTypeSQLite {
				env := "TEST_LOG_MYSQL_DSN"
				if dialect == common.DatabaseTypePostgreSQL {
					env = "TEST_LOG_POSTGRES_DSN"
				}
				dsn := os.Getenv(env)
				if dsn == "" {
					t.Skip(env + " is not configured")
				}
				if dialect == common.DatabaseTypeMySQL {
					driver = mysql.Open(dsn)
				} else {
					driver = postgres.Open(dsn)
				}
			}
			recorder := &migrationSQLRecorder{}
			db, err := gorm.Open(driver, &gorm.Config{Logger: recorder})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			oldDB, oldLogDB := DB, LOG_DB
			mainType, logType, memory := common.MainDatabaseType(), common.LogDatabaseType(), common.MemoryCacheEnabled
			DB, LOG_DB, common.MemoryCacheEnabled = db, db, false
			common.SetDatabaseTypes(dialect, dialect)
			initCol()
			t.Cleanup(func() {
				DB, LOG_DB, common.MemoryCacheEnabled = oldDB, oldLogDB, memory
				common.SetDatabaseTypes(mainType, logType)
				initCol()
			})
			require.NoError(t, db.AutoMigrate(&Log{}, &Channel{}))
			versionQuery := "select version()"
			if dialect == common.DatabaseTypeSQLite {
				versionQuery = "select sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Log(version)
			channel := Channel{Name: "log-page-test", Key: "unused"}
			require.NoError(t, db.Create(&channel).Error)
			t.Cleanup(func() { require.NoError(t, db.Delete(&channel).Error) })
			for i := range 6 {
				row := Log{UserId: 90001, Type: LogTypeConsume, CreatedAt: int64(100 + i/2), ModelName: "log-page-test", ChannelId: channel.Id, RequestId: string(rune('a' + i)), Group: "test", Other: `{"admin_info":{"secret":"private"}}`}
				if i == 5 {
					row.UserId = 90002
				}
				require.NoError(t, db.Create(&row).Error)
			}
			t.Cleanup(func() { require.NoError(t, db.Where("model_name = ?", "log-page-test").Delete(&Log{}).Error) })
			for _, user := range []bool{false, true} {
				for _, tc := range []struct {
					name         string
					offset, size int
					empty        bool
					count        int
				}{
					{"first-partial", 0, 10, false, 0}, {"last-partial", 4, 3, false, 0},
					{"full", 1, 2, false, 1}, {"out-of-range", 20, 3, false, 1},
					{"empty-first", 0, 3, true, 0}, {"unlimited", 0, -1, false, 1},
					{"zero-limit", 0, 0, false, 1}, {"negative-offset", -5, 10, false, 0},
				} {
					t.Run(tc.name+"/user="+map[bool]string{true: "yes", false: "no"}[user], func(t *testing.T) {
						filter := LogFilter{Type: LogTypeConsume, ModelName: "log-page-test", Group: "test", Channel: channel.Id, StartTimestamp: 100, EndTimestamp: 102}
						if tc.empty {
							filter.RequestId = "missing"
						}
						recorder.reset()
						var logs []*Log
						var total int64
						if user {
							logs, total, err = GetUserLogs(90001, filter, tc.offset, tc.size)
						} else {
							logs, total, err = GetAllLogs(filter, tc.offset, tc.size)
						}
						require.NoError(t, err)
						wantTotal := 6
						if user {
							wantTotal = 5
						}
						if tc.empty {
							wantTotal = 0
						}
						assert.EqualValues(t, wantTotal, total)
						start := max(0, tc.offset)
						end := wantTotal
						if tc.size >= 0 {
							end = min(end, start+tc.size)
						}
						require.Len(t, logs, max(0, end-start))
						for i, row := range logs {
							assert.Equal(t, string(rune('a'+wantTotal-1-start-i)), row.RequestId)
							if user {
								assert.Equal(t, 90001, row.UserId)
								assert.Equal(t, start+i+1, row.Id)
								assert.NotContains(t, row.Other, "secret")
							} else {
								assert.Equal(t, channel.Name, row.ChannelName)
							}
						}
						counts := 0
						for _, statement := range recorder.statements {
							if strings.Contains(strings.ToLower(statement), "count(") {
								counts++
							}
						}
						assert.Equal(t, tc.count, counts)
					})
				}
			}
		})
	}
}
