package model_setting

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ClientRule 按 Originator 和 User-Agent 中的标记匹配客户端。
type ClientRule struct {
	Originator string   `json:"originator,omitempty"`
	UAContains []string `json:"ua_contains,omitempty"`
}

// DownstreamClientPolicy 定义令牌鉴权通过后的客户端筛选规则。
type DownstreamClientPolicy struct {
	Enabled bool         `json:"enabled"`
	Allow   []ClientRule `json:"allow,omitempty"`
	Deny    []ClientRule `json:"deny,omitempty"`
}

// UnmarshalJSON 完整替换策略，防止配置热更新时残留已删除的规则。
func (p *DownstreamClientPolicy) UnmarshalJSON(data []byte) error {
	var next struct {
		Enabled *bool        `json:"enabled"`
		Allow   []ClientRule `json:"allow"`
		Deny    []ClientRule `json:"deny"`
	}
	if err := common.UnmarshalStrict(data, &next); err != nil || next.Enabled == nil ||
		*next.Enabled && len(next.Allow)+len(next.Deny) == 0 {
		return common.NewMessage("Invalid downstream client policy")
	}
	for i, rules := range [][]ClientRule{next.Allow, next.Deny} {
		for j := range rules {
			rule := &rules[j]
			rule.Originator = strings.ToLower(strings.TrimSpace(rule.Originator))
			for k, marker := range rule.UAContains {
				rule.UAContains[k] = strings.ToLower(strings.TrimSpace(marker))
				if rule.UAContains[k] == "" {
					return common.NewMessage("Invalid downstream client policy")
				}
			}
			if rule.Originator == "" && len(rule.UAContains) == 0 ||
				i == 0 && (rule.Originator == "" || len(rule.UAContains) == 0) {
				return common.NewMessage("Invalid downstream client policy")
			}
		}
	}
	*p = DownstreamClientPolicy{Enabled: *next.Enabled, Allow: next.Allow, Deny: next.Deny}
	return nil
}

// AllowsDownstreamClient 只筛选客户端声明的标识，调用前仍须完成令牌鉴权。
func AllowsDownstreamClient(originator, userAgent string) bool {
	common.OptionMapRWMutex.RLock()
	p := globalSettings.DownstreamClientPolicy
	common.OptionMapRWMutex.RUnlock()
	if !p.Enabled {
		return true
	}
	originator = strings.ToLower(strings.TrimSpace(originator))
	ua := strings.ToLower(userAgent)
	// 拒绝规则命中任意一项即生效，优先于要求全部匹配的允许规则。
	for _, rule := range p.Deny {
		if rule.Originator != "" && rule.Originator == originator {
			return false
		}
		for _, marker := range rule.UAContains {
			if strings.Contains(ua, marker) {
				return false
			}
		}
	}
	for _, rule := range p.Allow {
		if rule.Originator != originator {
			continue
		}
		matched := true
		for _, marker := range rule.UAContains {
			if !strings.Contains(ua, marker) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return len(p.Allow) == 0
}
