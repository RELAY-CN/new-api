package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type concurrencyUserResponse struct {
	ID                  int    `json:"id"`
	Username            string `json:"username"`
	DisplayName         string `json:"display_name"`
	MaxConcurrency      int    `json:"max_concurrency"`
	ReservedConcurrency int    `json:"reserved_concurrency"`
}

type updateConcurrencyUserRequest struct {
	MaxConcurrency      *int `json:"max_concurrency"`
	ReservedConcurrency *int `json:"reserved_concurrency"`
}

func GetSelfConcurrency(c *gin.Context) {
	id := c.GetInt("id")
	status, err := service.GetUserConcurrencyStatus(c.Request.Context(), []int{id})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, status[id])
}

func GetUsersConcurrency(c *gin.Context) {
	var ids []int
	for raw := range strings.SplitSeq(c.Query("ids"), ",") {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 || len(ids) >= 100 {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		ids = append(ids, id)
	}
	status, err := service.GetUserConcurrencyStatus(c.Request.Context(), ids)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, status)
}

func GetConcurrencyStatus(c *gin.Context) {
	active, capacity, err := service.GetConcurrencyStatus()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"active":   active,
		"capacity": capacity,
	})
}

func GetConcurrencyUsers(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	users, total, err := model.SearchUsers(
		c.Query("keyword"), "", nil, nil,
		pageInfo.GetStartIdx(), pageInfo.GetPageSize(),
		model.NewUserSortOptions("id", "asc"),
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	items := make([]concurrencyUserResponse, 0, len(users))
	for _, user := range users {
		item := concurrencyUserResponse{
			ID:          user.Id,
			Username:    user.Username,
			DisplayName: user.DisplayName,
		}
		if user.MaxConcurrency != nil {
			item.MaxConcurrency = *user.MaxConcurrency
		}
		if user.ReservedConcurrency != nil {
			item.ReservedConcurrency = *user.ReservedConcurrency
		}
		items = append(items, item)
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func UpdateConcurrencyUser(c *gin.Context) {
	userID, err := strconv.Atoi(c.Param("id"))
	if err != nil || userID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid user ID"))
		return
	}
	var request updateConcurrencyUserRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if request.MaxConcurrency == nil && request.ReservedConcurrency == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("At least one concurrency field is required"))
		return
	}
	if request.MaxConcurrency != nil && *request.MaxConcurrency < 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Maximum concurrency must be non-negative"))
		return
	}
	if request.ReservedConcurrency != nil && *request.ReservedConcurrency < 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Reserved concurrency must be non-negative"))
		return
	}

	user, err := model.UpdateUserConcurrency(userID, request.MaxConcurrency, request.ReservedConcurrency)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := service.RebuildUserConcurrencyReservations(); err != nil {
		common.SysError("publish concurrency configuration: " + err.Error())
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, concurrencyUserResponse{
		ID:                  user.Id,
		Username:            user.Username,
		DisplayName:         user.DisplayName,
		MaxConcurrency:      valueOrZero(user.MaxConcurrency),
		ReservedConcurrency: valueOrZero(user.ReservedConcurrency),
	})
}

func valueOrZero(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
