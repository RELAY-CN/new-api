package operation_setting

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// ChannelTestTarget 限定一个渠道的测试范围。空模型列表只使用该渠道的默认测试模型。
type ChannelTestTarget struct {
	ChannelID int      `json:"channel_id"`
	Models    []string `json:"models"`
}

// FingerprintOptions 是手动测试和定时采样共用的单轮配置。
type FingerprintOptions struct {
	WebSocket bool `json:"websocket" form:"websocket"`
	Stream    bool `json:"stream" form:"stream"`
	Parallel  bool `json:"parallel" form:"parallel"`
	Strict    bool `json:"strict" form:"strict"`
	Tokenizer bool `json:"tokenizer" form:"tokenizer"`
	Image     bool `json:"image" form:"image"`
}

// DefaultFingerprintOptions 默认通过 HTTP 并行流式采样，附加探测需要显式开启。
func DefaultFingerprintOptions() FingerprintOptions {
	return FingerprintOptions{Stream: true, Parallel: true}
}

type MonitorSetting struct {
	AutoTestChannelEnabled     bool                `json:"auto_test_channel_enabled"`
	AutoTestFingerprintEnabled bool                `json:"auto_test_fingerprint_enabled"`
	AutoTestChannelMinutes     float64             `json:"auto_test_channel_minutes"`
	ChannelTestMode            string              `json:"channel_test_mode"`
	ChannelTestConcurrency     int                 `json:"channel_test_concurrency"`
	ChannelTestTargets         []ChannelTestTarget `json:"channel_test_targets"`
	FingerprintTestTargets     []ChannelTestTarget `json:"fingerprint_test_targets"`
	AutoTestFingerprintMinutes int                 `json:"auto_test_fingerprint_minutes"`
	FingerprintTestConcurrency int                 `json:"fingerprint_test_concurrency"`
	FingerprintOptions         FingerprintOptions  `json:"fingerprint_options"`
}

const (
	ChannelTestModeScheduledAll    = "scheduled_all"
	ChannelTestModeAutoBanOnly     = "auto_ban_only"
	ChannelTestModePassiveRecovery = "passive_recovery"

	ChannelTestConcurrencyOptionKey = "monitor_setting.channel_test_concurrency"
	DefaultChannelTestConcurrency   = 1
	MaxChannelTestConcurrency       = 32
)

// 默认配置
var monitorSetting = MonitorSetting{
	AutoTestChannelEnabled:     false,
	AutoTestFingerprintEnabled: false,
	AutoTestChannelMinutes:     10,
	ChannelTestMode:            ChannelTestModeScheduledAll,
	ChannelTestConcurrency:     DefaultChannelTestConcurrency,
	ChannelTestTargets:         []ChannelTestTarget{},
	FingerprintTestTargets:     []ChannelTestTarget{},
	AutoTestFingerprintMinutes: 10,
	FingerprintTestConcurrency: DefaultChannelTestConcurrency,
	FingerprintOptions:         DefaultFingerprintOptions(),
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("monitor_setting", &monitorSetting)
}

func GetMonitorSetting() *MonitorSetting {
	s := monitorSetting.WithEnvironment()
	return &s
}

// WithEnvironment 在任务快照上应用环境覆盖，避免调度器读取配置时写入全局状态。
func (s MonitorSetting) WithEnvironment() MonitorSetting {
	if os.Getenv("CHANNEL_TEST_FREQUENCY") != "" {
		frequency, err := strconv.Atoi(os.Getenv("CHANNEL_TEST_FREQUENCY"))
		if err == nil && frequency > 0 {
			s.AutoTestChannelEnabled = true
			s.AutoTestChannelMinutes = float64(frequency)
			s.ChannelTestMode = ChannelTestModeScheduledAll
		}
	}
	if enabled, ok := os.LookupEnv("CHANNEL_TEST_ENABLED"); ok {
		parsed, err := strconv.ParseBool(enabled)
		if err == nil {
			s.AutoTestChannelEnabled = parsed
		}
	}
	switch s.ChannelTestMode {
	case ChannelTestModeAutoBanOnly, ChannelTestModePassiveRecovery:
	default:
		s.ChannelTestMode = ChannelTestModeScheduledAll
	}
	s.ChannelTestConcurrency = NormalizeChannelTestConcurrency(s.ChannelTestConcurrency)
	return s
}

// ParseMonitorSetting 在保存或重载时生成独立快照，同一轮任务只使用一版配置。
func ParseMonitorSetting(raw map[string]string) (MonitorSetting, error) {
	var s MonitorSetting
	var err error
	s.AutoTestChannelEnabled, err = strconv.ParseBool(raw["monitor_setting.auto_test_channel_enabled"])
	if err != nil {
		return s, err
	}
	s.AutoTestFingerprintEnabled, err = strconv.ParseBool(raw["monitor_setting.auto_test_fingerprint_enabled"])
	if err != nil {
		return s, err
	}
	s.ChannelTestMode = raw["monitor_setting.channel_test_mode"]
	switch s.ChannelTestMode {
	case ChannelTestModeScheduledAll, ChannelTestModeAutoBanOnly, ChannelTestModePassiveRecovery:
	default:
		return s, fmt.Errorf("invalid channel test mode")
	}
	const maxMinutes = math.MaxInt64 / int64(time.Minute)
	s.AutoTestChannelMinutes, err = strconv.ParseFloat(raw["monitor_setting.auto_test_channel_minutes"], 64)
	if err != nil || math.IsNaN(s.AutoTestChannelMinutes) || s.AutoTestChannelMinutes < 0 || s.AutoTestChannelMinutes > float64(maxMinutes) {
		return s, fmt.Errorf("invalid numeric value: monitor_setting.auto_test_channel_minutes")
	}
	s.AutoTestFingerprintMinutes, err = strconv.Atoi(raw["monitor_setting.auto_test_fingerprint_minutes"])
	if err != nil || s.AutoTestFingerprintMinutes < 1 || int64(s.AutoTestFingerprintMinutes) > maxMinutes {
		return s, common.NewMessage("Interval must be at least 1 minute")
	}
	for key, target := range map[string]*int{
		ChannelTestConcurrencyOptionKey:                &s.ChannelTestConcurrency,
		"monitor_setting.fingerprint_test_concurrency": &s.FingerprintTestConcurrency,
	} {
		if err := ValidateChannelTestConcurrency(raw[key]); err != nil {
			return s, err
		}
		*target, _ = strconv.Atoi(raw[key])
	}
	s.ChannelTestTargets, err = ParseChannelTestTargets(raw["monitor_setting.channel_test_targets"])
	if err != nil {
		return s, err
	}
	s.FingerprintTestTargets, err = ParseChannelTestTargets(raw["monitor_setting.fingerprint_test_targets"])
	if err != nil {
		return s, err
	}
	s.FingerprintOptions = DefaultFingerprintOptions()
	options := []byte(raw["monitor_setting.fingerprint_options"])
	if common.GetJsonType(options) != "object" || common.UnmarshalStrict(options, &s.FingerprintOptions) != nil {
		return s, common.NewMessage("Invalid parameters")
	}
	return s.WithEnvironment(), nil
}

// ParseChannelTestTargets 拒绝无效的测试范围，防止拼错字段时退回默认模型。
func ParseChannelTestTargets(raw string) ([]ChannelTestTarget, error) {
	var targets []ChannelTestTarget
	if err := common.UnmarshalStrict([]byte(raw), &targets); err != nil || targets == nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	seen := make(map[int]bool, len(targets))
	for _, target := range targets {
		if target.ChannelID <= 0 || seen[target.ChannelID] || target.Models == nil {
			return nil, common.NewMessage("Invalid parameters")
		}
		seen[target.ChannelID] = true
		models := make(map[string]bool, len(target.Models))
		for _, name := range target.Models {
			if name == "" || strings.TrimSpace(name) != name || strings.Contains(name, ",") || models[name] {
				return nil, common.NewMessage("Invalid parameters")
			}
			models[name] = true
		}
	}
	return targets, nil
}

func NormalizeChannelTestConcurrency(concurrency int) int {
	if concurrency < 1 {
		return DefaultChannelTestConcurrency
	}
	if concurrency > MaxChannelTestConcurrency {
		return MaxChannelTestConcurrency
	}
	return concurrency
}

func ValidateChannelTestConcurrency(value string) error {
	concurrency, err := strconv.Atoi(value)
	if err != nil || concurrency < 1 || concurrency > MaxChannelTestConcurrency {
		return fmt.Errorf("channel test concurrency must be between 1 and %d", MaxChannelTestConcurrency)
	}
	return nil
}
