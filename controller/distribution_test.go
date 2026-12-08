package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDistributionRedemptionWithoutPayment(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Redemption{}))
	payment := operation_setting.GetPaymentSetting()
	previous := *payment
	payment.ComplianceConfirmed = false
	t.Cleanup(func() { *payment = previous })
	user := model.User{Username: "distribution", AffCode: "distribution", Quota: 100, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&user).Error)

	// 直接测试控制器的额度行为；路由测试另行验证管理员和用户鉴权。
	request := func(handler gin.HandlerFunc, body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Set("id", user.Id)
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		handler(c)
		return response
	}
	var issued struct {
		Success bool     `json:"success"`
		Data    []string `json:"data"`
	}
	response := request(AddRedemption, `{"name":"distribution","count":1,"quota":50}`)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &issued))
	require.True(t, issued.Success, response.Body.String())
	require.Len(t, issued.Data, 1)
	payload, err := common.Marshal(map[string]string{"key": issued.Data[0]})
	require.NoError(t, err)
	for _, wantSuccess := range []bool{true, false} {
		response = request(TopUp, string(payload))
		var result struct {
			Success bool `json:"success"`
			Data    int  `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.Equal(t, wantSuccess, result.Success)
		if wantSuccess {
			assert.Equal(t, 50, result.Data)
		}
		require.NoError(t, db.First(&user, user.Id).Error)
		assert.Equal(t, 150, user.Quota, "重复兑换不能再次增加额度")
	}
	response = request(AddRedemption, `{"name":"invalid","count":1,"quota":-1}`)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &issued))
	assert.False(t, issued.Success)
}
