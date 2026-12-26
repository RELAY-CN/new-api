package middleware

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	if _, preparedPluginRoute := c.Get(pluginruntime.ContextKeyRouteRequest); !preparedPluginRoute || !RespondTaskPluginError(c, &dto.TaskError{
		Code:       codeStr,
		Message:    message,
		StatusCode: statusCode,
	}) {
		c.JSON(statusCode, gin.H{
			"error": gin.H{
				"message": types.ErrorMessage(common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)), false),
				"type":    "new_api_error",
				"code":    codeStr,
			},
		})
	}
	c.Abort()
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", userId, types.ErrorMessage(common.PublicErrorText(message), false)))
}

// 先中止鉴权失败的请求，仅允许唯一归属的原生路由定制错误正文。
func abortTokenAuthMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	c.Abort()
	if !respondEarlyNativeAuthError(c, statusCode) {
		codeStr := ""
		if len(code) > 0 {
			codeStr = string(code[0])
		}
		c.JSON(statusCode, gin.H{"error": gin.H{
			"message": types.ErrorMessage(common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)), false),
			"type":    "new_api_error",
			"code":    codeStr,
		}})
	}
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", c.GetInt("id"), types.ErrorMessage(common.PublicErrorText(message), false)))
}

// 原文预算等待超时返回 429，超过请求体积上限返回 413，其余读取或解析错误返回 400。
func invalidRequestStatus(err error) int {
	if errors.Is(err, errBodyQueueFull) {
		return http.StatusTooManyRequests
	}
	if common.IsRequestBodyTooLargeError(err) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	c.JSON(statusCode, gin.H{
		"description": common.PublicErrorText(description),
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
