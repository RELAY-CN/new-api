package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// PreviewChannelIDReorder 返回渠道主键连续化的影响面和阻断原因。
func PreviewChannelIDReorder(c *gin.Context) {
	preview, err := model.PreviewChannelIDReorder(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, preview)
}

// ReorderChannelIDs 执行渠道主键重排。该接口只允许根管理员调用，前端必须先完成预览和二次确认。
func ReorderChannelIDs(c *gin.Context) {
	result, err := model.ReorderChannelIDs()
	if err != nil {
		if errors.Is(err, model.ErrChannelIDReorderBlocked) {
			common.ApiErrorStatus(c, http.StatusConflict, err)
			return
		}
		common.ApiError(c, err)
		return
	}
	if result.SequenceReset {
		if err := service.ClearChannelAffinityForMaintenance(); err != nil {
			result.CompletionError = err.Error()
		} else if err := model.LoadOptionsFromDatabase(); err != nil {
			result.CompletionError = err.Error()
		} else if err := model.FinishChannelIDMaintenance(); err != nil {
			result.CompletionError = err.Error()
		} else {
			result.Completed = true
		}
	} else {
		result.CompletionError = result.SequenceError
	}
	common.ApiSuccess(c, result)
}
