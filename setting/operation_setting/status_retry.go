package operation_setting

import (
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// StatusRetryPolicy 为特定上游状态码指定单请求重试上限和等待策略。
type StatusRetryPolicy struct {
	Enabled                  bool
	Codes                    []StatusCodeRange
	MaxRetries               int
	Mode                     string
	IntervalMs, MinMs, MaxMs int
}

// ParseStatusRetryPolicy 在写入选项前校验整组设置，避免零间隔或无上限重试。
func ParseStatusRetryPolicy(options map[string]string) (StatusRetryPolicy, error) {
	p := StatusRetryPolicy{Mode: options["StatusRetryMode"]}
	switch p.Mode {
	case "fixed", "random", "codex":
	default:
		return p, common.NewMessage("Invalid parameters")
	}
	if options["StatusRetryEnabled"] != "true" && options["StatusRetryEnabled"] != "false" {
		return p, common.NewMessage("Invalid parameters")
	}
	p.Enabled = options["StatusRetryEnabled"] == "true"
	var err error
	p.Codes, err = ParseHTTPStatusCodeRanges(options["StatusRetryCodes"])
	if err != nil || len(p.Codes) == 0 || p.Codes[0].Start < 400 || !slices.ContainsFunc(p.Codes, func(r StatusCodeRange) bool {
		return r.Start != r.End || !IsAlwaysSkipRetryStatusCode(r.Start)
	}) {
		return p, common.NewMessage("Invalid status code rules")
	}
	p.MaxRetries, err = strconv.Atoi(options["StatusRetryMax"])
	if err != nil || p.MaxRetries < 1 || p.MaxRetries > 99 {
		return p, common.NewMessage("Enter an integer from 1 to 99")
	}
	for key, dest := range map[string]*int{
		"StatusRetryIntervalMs": &p.IntervalMs, "StatusRetryMinMs": &p.MinMs, "StatusRetryMaxMs": &p.MaxMs,
	} {
		*dest, err = strconv.Atoi(options[key])
		if err != nil || *dest < 1 || *dest > 300_000 {
			return p, common.NewMessage("Enter an interval from 1 to 300000 ms")
		}
	}
	if p.MinMs > p.MaxMs {
		return p, common.NewMessage("Maximum interval must be at least the minimum")
	}
	return p, nil
}

// Matches 保留系统对超时状态的强制排除，即使配置的范围包含它们。
func (p StatusRetryPolicy) Matches(code int) bool {
	return p.Enabled && !IsAlwaysSkipRetryStatusCode(code) && shouldMatchStatusCodeRanges(p.Codes, code)
}

// Delay 按整个请求的重试序号计算，第一次重试序号为 1。
func (p StatusRetryPolicy) Delay(retry int) time.Duration {
	switch p.Mode {
	case "random":
		return time.Duration(p.MinMs+rand.IntN(p.MaxMs-p.MinMs+1)) * time.Millisecond
	case "codex":
		// 参考 Codex 的 200ms 指数退避与 ±10% 抖动。移位前封顶以防溢出。
		base := 200 * time.Millisecond << min(max(retry-1, 0), 8)
		return min(30*time.Second, time.Duration(float64(base)*(0.9+0.2*rand.Float64())))
	default:
		return time.Duration(p.IntervalMs) * time.Millisecond
	}
}
