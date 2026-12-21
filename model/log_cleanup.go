package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// PurgeDatabaseLogs 清除历史记录并回收空间。表名只来自这里的固定清单，禁止级联删除。
func PurgeDatabaseLogs(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if DB == nil || LOG_DB == nil {
		return errors.New("database unavailable")
	}
	mainDB := DB.WithContext(ctx)
	tables := []string{"logs", "audit_logs"}
	// 分库后主库仍会迁移 logs，切换前也可能已经存在 audit_logs。
	if LOG_DB != DB {
		existing, err := mainDB.Migrator().GetTables()
		if err != nil {
			return fmt.Errorf("inspect main database: %w", err)
		}
		if !slices.Contains(existing, "audit_logs") {
			tables = []string{"logs"}
		}
	}
	tables = append(tables, "perf_metrics", "quota_data")
	// 每类最新任务用于调度与节点同步，运行中的任务也必须保留。
	if _, err := DeleteFinishedSystemTasks(ctx, common.GetTimestamp()+1); err != nil {
		return fmt.Errorf("clean system task history: %w", err)
	}
	CacheQuotaDataLock.Lock()
	err := purgeLogTables(mainDB, common.MainDatabaseType(), tables)
	if err == nil {
		// 与 SaveQuotaDataCache 互斥，避免下次落盘恢复已清理的统计。
		clear(CacheQuotaData)
	}
	CacheQuotaDataLock.Unlock()
	if err != nil {
		return fmt.Errorf("clear main database history: %w", err)
	}
	if err := optimizeLogTables(mainDB, common.MainDatabaseType(), append(tables, "system_tasks")); err != nil {
		return fmt.Errorf("optimize main database: %w", err)
	}
	if LOG_DB != DB {
		logs := LOG_DB.WithContext(ctx)
		logTables := []string{"logs", "audit_logs"}
		if err := purgeLogTables(logs, common.LogDatabaseType(), logTables); err != nil {
			return fmt.Errorf("clear log database history: %w", err)
		}
		if err := optimizeLogTables(logs, common.LogDatabaseType(), logTables); err != nil {
			return fmt.Errorf("optimize log database: %w", err)
		}
	}
	return nil
}

func purgeLogTables(db *gorm.DB, dialect common.DatabaseType, tables []string) error {
	switch dialect {
	case common.DatabaseTypeSQLite:
		return db.Transaction(func(tx *gorm.DB) error {
			for _, table := range tables {
				if err := tx.Exec("DELETE FROM " + table).Error; err != nil {
					return fmt.Errorf("%s: %w", table, err)
				}
			}
			return nil
		})
	case common.DatabaseTypePostgreSQL:
		return db.Exec("TRUNCATE TABLE " + strings.Join(tables, ", ")).Error
	case common.DatabaseTypeMySQL, common.DatabaseTypeClickHouse:
		// MySQL 的 TRUNCATE 隐式提交，分库也没有跨库事务，失败时必须报告实际出错的表。
		for _, table := range tables {
			statement := "TRUNCATE TABLE " + table
			if dialect == common.DatabaseTypeClickHouse {
				statement += " SYNC"
			}
			if err := db.Exec(statement).Error; err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported database: %s", dialect)
	}
}

func optimizeLogTables(db *gorm.DB, dialect common.DatabaseType, tables []string) error {
	switch dialect {
	case common.DatabaseTypeSQLite:
		// VACUUM 不能在事务内运行。WAL 还有读者时，checkpoint 通过结果行报告阻塞。
		if err := db.Exec("VACUUM").Error; err != nil {
			return err
		}
		if err := db.Exec("PRAGMA optimize").Error; err != nil {
			return err
		}
		var busy, pages, checkpointed int
		if err := db.Raw("PRAGMA wal_checkpoint(TRUNCATE)").Row().Scan(&busy, &pages, &checkpointed); err != nil {
			return err
		}
		if busy != 0 {
			return errors.New("SQLite WAL checkpoint blocked by another connection")
		}
	case common.DatabaseTypeMySQL:
		// OPTIMIZE 即使返回 SQL 成功，也可能在结果行中报告某个表重建失败。
		rows, err := db.Raw("OPTIMIZE TABLE " + strings.Join(tables, ", ")).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		var optimized int
		for rows.Next() {
			var table, op, kind, message string
			if err := rows.Scan(&table, &op, &kind, &message); err != nil {
				return err
			}
			if kind == "error" || (kind == "status" && message != "OK") {
				return fmt.Errorf("%s: %s", table, message)
			}
			if kind == "status" {
				optimized++
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if optimized != len(tables) {
			return errors.New("incomplete MySQL table optimization")
		}
	case common.DatabaseTypePostgreSQL:
		// TRUNCATE 已归还整表空间。仅部分删除的任务表需要 FULL 才能归还中间的空页。
		for _, table := range tables {
			statement := "ANALYZE " + table
			if table == "system_tasks" {
				statement = "VACUUM (FULL, ANALYZE) system_tasks"
			}
			if err := db.Exec(statement).Error; err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
	case common.DatabaseTypeClickHouse:
		// MergeTree 在 TRUNCATE ... SYNC 时移除数据分区，空表无需再做合并。
	default:
		return fmt.Errorf("unsupported database: %s", dialect)
	}
	return nil
}
