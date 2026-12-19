package model

import "errors"

var errRetiredFrontendOption = errors.New("frontend feature settings have been removed")

// 退役功能的旧配置保留在数据库中作历史数据，但不再进入运行时配置或允许更新。
var retiredFrontendOptionKeys = map[string]struct{}{
	"UptimeKumaUrl":                       {},
	"UptimeKumaSlug":                      {},
	"console_setting.uptime_kuma_groups":  {},
	"console_setting.uptime_kuma_enabled": {},
	"Chats":                               {},
	"checkin_setting.enabled":             {},
	"checkin_setting.min_quota":           {},
	"checkin_setting.max_quota":           {},
	"WorkerUrl":                           {},
	"WorkerValidKey":                      {},
	"WorkerAllowHttpImageRequestEnabled":  {},
	"TurnstileCheckEnabled":               {},
	"TurnstileSiteKey":                    {},
	"TurnstileSecretKey":                  {},
	"model_deployment.ionet.enabled":      {},
	"model_deployment.ionet.api_key":      {},
}

func isRetiredFrontendOptionKey(key string) bool {
	_, ok := retiredFrontendOptionKeys[key]
	return ok
}
