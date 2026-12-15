package operation_setting

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const SystemTaskRetentionDaysOptionKey = "system_task_setting.retention_days"
const ModelSyncIntervalKey = "system_task_setting.model_sync_interval_hours"

// SystemTaskSetting controls the history of system tasks.
type SystemTaskSetting struct {
	// RetentionDays is how long finished tasks are kept; a daily task deletes
	// older ones.
	RetentionDays          int `json:"retention_days"`
	ModelSyncIntervalHours int `json:"model_sync_interval_hours"`
}

var systemTaskSetting = SystemTaskSetting{
	RetentionDays: 30,
}

func init() {
	config.GlobalConfig.Register("system_task_setting", &systemTaskSetting)
}

func GetSystemTaskSetting() *SystemTaskSetting {
	return &systemTaskSetting
}

func ValidateSystemTaskRetentionDays(value string) error {
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 {
		return common.NewMessage("System task history must be kept for at least 1 day")
	}
	return nil
}

func ValidateModelSyncInterval(value string) error {
	hours, err := strconv.Atoi(value)
	if err != nil || hours < 0 || hours > 8760 {
		return common.NewMessage("Model sync interval must be between 0 and 8760 hours")
	}
	return nil
}
