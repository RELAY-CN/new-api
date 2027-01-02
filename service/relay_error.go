package service

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if RelayOutputStarted(c) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if types.IsChannelError(err) {
		if retryTimes <= 0 && RequestPolicy(c).statusRetry != nil {
			return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
		}
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	skipCode := operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode())
	if !skipCode && err.Source() != "local" {
		if decision, matched := DecideStatusRetry(c, err.StatusCode); matched {
			return decision
		}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if skipCode || operation_setting.IsAlwaysSkipRetryStatusCode(code) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

// RelayOutputStarted 判断客户端是否已收到保活以外的输出，重试时需穿过插件包装的写入器。
func RelayOutputStarted(c *gin.Context) bool {
	if c == nil || c.Writer == nil || !c.Writer.Written() {
		return false
	}
	var writer http.ResponseWriter = c.Writer
	for writer != nil {
		if stream, ok := writer.(interface{ OnlyKeepAliveWritten() bool }); ok {
			return !stream.OnlyKeepAliveWritten()
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		writer = unwrapper.Unwrap()
	}
	return true
}

// DecideStatusRetry 命中时独占本次决策，耗尽后也不能回退到普通重试。
func DecideStatusRetry(c *gin.Context, code int) (PolicyDecision, bool) {
	state := RequestPolicy(c)
	rule := state.statusRetry
	if rule == nil {
		rule = &model.CurrentRequestPolicy().StatusRetry
	}
	if !rule.Matches(code) {
		return PolicyDecision{}, false
	}
	if RelayOutputStarted(c) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}, true
	}
	// Attempts 包括首次请求，换组或错误码变化不会重置它。
	state.statusRetry = rule
	if state.Attempts > rule.MaxRetries {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "status_retry"}, true
	}
	return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "status_retry"}, true
}

// RemainingRetries 保留普通请求的分组计数。命中过指定规则后，已用次数也从默认额度中扣除。
func (p *RetryParam) RemainingRetries() int {
	used := p.GetRetry()
	if state := RequestPolicy(p.Ctx); state.statusRetry != nil {
		used = max(used, state.Attempts-1)
	}
	return common.RetryTimes - used
}

// NextAttempt 在释放渠道名额后等待，客户端取消时不再发起下一次请求。
func (p *RetryParam) NextAttempt(decision PolicyDecision) bool {
	if decision.Action != "retry" {
		return false
	}
	p.IncreaseRetry()
	if decision.Source != "status_retry" {
		return p.GetRetry() <= common.RetryTimes
	}
	state := RequestPolicy(p.Ctx)
	ctx := p.Ctx.Request.Context()
	select {
	case <-ctx.Done():
		return false
	case <-time.After(state.statusRetry.Delay(state.Attempts)):
	}
	// 默认分组额度耗尽时，选路可能已经预置了末组之后的下标。
	if p.TokenGroup == "auto" && common.GetContextKeyBool(p.Ctx, constant.ContextKeyTokenCrossGroupRetry) {
		groups := GetRequestAutoGroups(p.Ctx, common.GetContextKeyString(p.Ctx, constant.ContextKeyUserGroup))
		if p.Ctx.GetInt(string(constant.ContextKeyAutoGroupIndex)) >= len(groups) {
			common.SetContextKey(p.Ctx, constant.ContextKeyAutoGroupIndex, 0)
		}
	}
	return ctx.Err() == nil
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if err == nil {
		return
	}
	upstreamURLs := common.UpstreamAddresses(c)
	displayReason := err.ClientMessage(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))
	logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(displayReason)))
	if ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			DisableChannel(channelError, displayReason)
		})
	}

	RecordRelayErrorLog(c, channelError.ChannelId, err, relayInfo)
}

// RecordRelayErrorLog writes the error log of a failed relay request when
// error logs are on, and always for a stream the upstream ended without
// output. channelId is 0 for a request that reached no channel.
func RecordRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	// A stream the upstream ended without output leaves no consume log once
	// it is refunded, so it is logged even with error logs off.
	emptyFailure := relayInfo != nil && relayInfo.StreamStatus.EndedWithoutEvent()
	if (!constant.ErrorLogEnabled && !emptyFailure) || !types.IsRecordErrorLog(err) {
		return
	}
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	other := model.NewLogOther()
	if c.Request != nil && c.Request.URL != nil {
		other.SetPublic("request_path", c.Request.URL.Path)
	}
	other.SetPublic("error_type", err.GetErrorType())
	other.SetPublic("error_code", err.GetErrorCode())
	other.SetPublic("status_code", err.StatusCode)
	if emptyFailure {
		other.SetPublic("empty_failure", true)
	}
	AppendRelayLogAdminInfo(c, relayInfo, other)
	appendRequestPluginRecord(relayInfo, other)
	AppendResponseModelLogInfo(relayInfo, other)
	AppendTaskPluginContextAuditInfo(c, other)
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	reason := err.ClientMessage(err.MaskSensitiveErrorWithStatusCode(common.UpstreamAddresses(c)...))
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, reason, tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
}
