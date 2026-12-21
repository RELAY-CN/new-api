package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDatabaseLogPurgeRequiresRootSessionAndOneTimeProof(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}))
	const path = "/api/system-task/log-cleanup?scope=all"
	const body = `{"confirmation":"PURGE LOGS"}`
	op := service.VerificationOperation{Scope: "admin.logs.purge"}
	request := func(url, data, proof string) *httptest.ResponseRecorder {
		return securityEnrollmentRequest(http.MethodPost, url, data, proof, identity, CreateLogCleanupSystemTask)
	}
	for _, role := range []int{common.RoleCommonUser, common.RoleAdminUser} {
		require.NoError(t, model.DB.Model(user).Update("role", role).Error)
		_, err := service.GetVerificationRequirements(identity, op.Scope)
		require.ErrorIs(t, err, service.ErrVerificationForbidden)
	}
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	pat := identity
	pat.SessionID = model.AccessTokenSessionID(1)
	_, err := service.GetVerificationRequirements(pat, op.Scope)
	require.ErrorIs(t, err, service.ErrVerificationForbidden)
	assert.Equal(t, http.StatusBadRequest, request(path, "{}", "").Code)
	assert.Equal(t, http.StatusBadRequest, request(path+"&scope=all", body, "").Code)
	assert.Equal(t, http.StatusBadRequest, request(path+"&target_timestamp=1", body, "").Code)
	assert.Equal(t, http.StatusForbidden, request(path, body, "").Code)
	other := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasskeyRegister}, service.VerificationMethodPassword)
	assert.Equal(t, http.StatusForbidden, request(path, body, other).Code)
	task, err := model.GetActiveSystemTask(model.SystemTaskTypeLogCleanup)
	require.NoError(t, err)
	require.Nil(t, task)
	proof := issueSecurityEnrollmentProof(t, identity, op, service.VerificationMethodPassword)
	response := request(path, body, proof)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	task, err = model.GetActiveSystemTask(model.SystemTaskTypeLogCleanup)
	require.NoError(t, err)
	require.NotNil(t, task)
	var payload service.LogCleanupPayload
	require.NoError(t, task.DecodePayload(&payload))
	assert.True(t, payload.PurgeAll)
	assert.Equal(t, user.Id, payload.RequestedBy)
	assert.NotContains(t, task.Payload, proof)
	assert.Equal(t, http.StatusForbidden, request(path, body, proof).Code)
	assert.Equal(t, http.StatusConflict, request("/api/system-task/log-cleanup?target_timestamp=1", "", "").Code)
}

func TestSystemTaskListFiltersAndPaginationResponse(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	require.NoError(t, db.Create(&[]model.SystemTask{
		{TaskID: "older", Type: model.SystemTaskTypeModelUpdate, Status: model.SystemTaskStatusFailed},
		{TaskID: "newer", Type: model.SystemTaskTypeModelUpdate, Status: model.SystemTaskStatusFailed},
		{TaskID: "other-status", Type: model.SystemTaskTypeModelUpdate, Status: model.SystemTaskStatusSucceeded},
		{TaskID: "other-type", Type: model.SystemTaskTypeChannelTest, Status: model.SystemTaskStatusFailed},
	}).Error)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/system-task/list?scope=history&type=model_update&status=failed&offset=1&limit=1", nil)
	ListSystemTasks(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool                       `json:"success"`
		Total   int64                      `json:"total"`
		Data    []model.SystemTaskResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.EqualValues(t, 2, response.Total)
	require.Len(t, response.Data, 1)
	assert.Equal(t, "older", response.Data[0].TaskID)
}

func TestSystemTaskInvalidFiltersAreRejected(t *testing.T) {
	for _, tc := range []struct {
		query   string
		handler gin.HandlerFunc
	}{
		{"?scope=invalid", ListSystemTasks},
		{"?status=unknown", ListSystemTasks},
		{"?offset=-1", ListSystemTasks},
		{"?limit=invalid", ListSystemTasks},
		{"?status=unknown", DeleteSystemTaskHistory},
		{"?scope=invalid", DeleteSystemTaskHistory},
	} {
		t.Run(tc.query, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/"+tc.query, nil)
			tc.handler(c)
			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.JSONEq(t, `{"success":false,"message":"invalid system task filters"}`, recorder.Body.String())
		})
	}
}
