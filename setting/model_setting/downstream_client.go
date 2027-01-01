package model_setting

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ClientRule 组合匹配 Originator 与 User-Agent 标记。
type ClientRule struct {
	Originator string   `json:"originator,omitempty"`
	UAContains []string `json:"ua_contains,omitempty"`
}

// DownstreamClientPolicy 定义令牌鉴权通过后的客户端筛选规则。
type DownstreamClientPolicy struct {
	Enabled bool         `json:"enabled"`
	Allow   []ClientRule `json:"allow,omitempty"`
	Deny    []ClientRule `json:"deny,omitempty"`
	valid   bool
}

// UnmarshalJSON 完整替换策略，防止配置热更新时残留已删除的规则。
func (p *DownstreamClientPolicy) UnmarshalJSON(data []byte) error {
	// 配置管理器会忽略嵌套对象的解码错误，保留一个无效规则让策略重载后仍保持拒绝。
	*p = DownstreamClientPolicy{Enabled: true, Allow: []ClientRule{{}}}
	var next struct {
		Enabled *bool        `json:"enabled"`
		Allow   []ClientRule `json:"allow"`
		Deny    []ClientRule `json:"deny"`
	}
	if err := common.UnmarshalStrict(data, &next); err != nil || next.Enabled == nil {
		return common.NewMessage("Invalid downstream client policy")
	}
	for _, rules := range [][]ClientRule{next.Allow, next.Deny} {
		for j := range rules {
			rule := &rules[j]
			rule.Originator = strings.ToLower(strings.TrimSpace(rule.Originator))
			for k, marker := range rule.UAContains {
				rule.UAContains[k] = strings.ToLower(strings.TrimSpace(marker))
				if rule.UAContains[k] == "" {
					return common.NewMessage("Invalid downstream client policy")
				}
			}
			if rule.Originator == "" && len(rule.UAContains) == 0 {
				return common.NewMessage("Invalid downstream client policy")
			}
		}
	}
	*p = DownstreamClientPolicy{Enabled: *next.Enabled, Allow: next.Allow, Deny: next.Deny, valid: true}
	return nil
}

// AllowsDownstreamClient 只筛选客户端声明的标识，调用前仍须完成令牌鉴权。
func AllowsDownstreamClient(originator, userAgent string) bool {
	common.OptionMapRWMutex.RLock()
	p := globalSettings.DownstreamClientPolicy
	common.OptionMapRWMutex.RUnlock()
	if !p.valid {
		return false
	}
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
		if rule.Originator != "" && rule.Originator != originator {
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
