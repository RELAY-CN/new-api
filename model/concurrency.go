package model

import (
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ConcurrencyRevisionOptionKey = "concurrency_setting.revision"

// 事务成功提交后才通知单机准入缓存，避免用未提交的新版本标记旧快照。
var concurrencyGeneration atomic.Uint64

func ConcurrencyGeneration() uint64 { return concurrencyGeneration.Load() }

func InvalidateConcurrencyConfig() { concurrencyGeneration.Add(1) }

type UserConcurrencyConfig struct {
	ID       int `gorm:"column:id"`
	Maximum  int `gorm:"column:max_concurrency"`
	Reserved int `gorm:"column:reserved_concurrency"`
}

type ConcurrencyConfig struct {
	Revision int64
	Capacity int
	Users    []UserConcurrencyConfig
}

// LockConcurrencyConfig 串行化容量和保底配置的写入，包括从零新增的用户。
// 无条件 UPDATE 也能在 SQLite 获取写锁，避免读快照之后再升级锁。
func LockConcurrencyConfig(tx *gorm.DB) (int, error) {
	for _, option := range []Option{
		{Key: operation_setting.GlobalConcurrencyCapacityOptionKey, Value: "0"},
		{Key: ConcurrencyRevisionOptionKey, Value: "1"},
	} {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&option).Error; err != nil {
			return 0, err
		}
	}
	if err := tx.Model(&Option{}).Where(map[string]any{"key": operation_setting.GlobalConcurrencyCapacityOptionKey}).Update("value", gorm.Expr("value")).Error; err != nil {
		return 0, err
	}
	var option Option
	if err := lockForUpdate(tx).Where(map[string]any{"key": operation_setting.GlobalConcurrencyCapacityOptionKey}).First(&option).Error; err != nil {
		return 0, err
	}
	return strconv.Atoi(option.Value)
}

func bumpConcurrencyRevision(tx *gorm.DB) error {
	var option Option
	if err := lockForUpdate(tx).Where(map[string]any{"key": ConcurrencyRevisionOptionKey}).First(&option).Error; err != nil {
		return err
	}
	revision, err := strconv.ParseInt(option.Value, 10, 64)
	if err != nil {
		return err
	}
	return tx.Model(&option).Update("value", strconv.FormatInt(revision+1, 10)).Error
}

func ConcurrencyRevision() (int64, error) {
	var option Option
	if err := DB.Where(map[string]any{"key": ConcurrencyRevisionOptionKey}).First(&option).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return strconv.ParseInt(option.Value, 10, 64)
}

// LoadConcurrencyConfig 在配置锁内读取一致快照；只有版本变化或 Redis 丢失时重建。
func LoadConcurrencyConfig() (config ConcurrencyConfig, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		capacity, err := LockConcurrencyConfig(tx)
		if err != nil {
			return err
		}
		config.Capacity = capacity
		var revision Option
		if err := tx.Where(map[string]any{"key": ConcurrencyRevisionOptionKey}).First(&revision).Error; err != nil {
			return err
		}
		config.Revision, err = strconv.ParseInt(revision.Value, 10, 64)
		if err != nil {
			return err
		}
		return tx.Model(&User{}).Select("id, max_concurrency, reserved_concurrency").Where("max_concurrency > ? OR reserved_concurrency > ?", 0, 0).Find(&config.Users).Error
	})
	return
}

func validateGlobalConcurrencyWithTx(tx *gorm.DB, capacity int) error {
	var rows []UserConcurrencyConfig
	// 用当前读取得总量，不能使用获取配置锁之前的 MySQL 一致性快照。
	if err := lockForUpdate(tx).Model(&User{}).Select("id, reserved_concurrency").Where("reserved_concurrency > ?", 0).Find(&rows).Error; err != nil {
		return err
	}
	remaining := capacity
	for _, user := range rows {
		if user.Reserved > remaining {
			return common.NewMessage("Global capacity cannot be lower than existing reserved concurrency")
		}
		remaining -= user.Reserved
	}
	return nil
}

// updateConcurrencyOptionWithTx 覆盖所有批量设置入口，保持总容量与用户保底的同一写入边界。
func updateConcurrencyOptionWithTx(tx *gorm.DB, values map[string]string) error {
	value, ok := values[operation_setting.GlobalConcurrencyCapacityOptionKey]
	if !ok {
		return nil
	}
	if _, err := LockConcurrencyConfig(tx); err != nil {
		return err
	}
	capacity, err := strconv.Atoi(value)
	if err != nil {
		return err
	}
	if err := validateGlobalConcurrencyWithTx(tx, capacity); err != nil {
		return err
	}
	return bumpConcurrencyRevision(tx)
}
