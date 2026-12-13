package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// ChannelIDMaintenanceGuard 维护进程只提供登录、只读页面依赖和渠道维护接口。
func ChannelIDMaintenanceGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !model.ChannelIDMaintenanceMode() {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		allowed := strings.HasPrefix(path, "/api/maintenance/channel-ids/") ||
			path == "/api/user/login" || path == "/api/user/logout" ||
			strings.HasPrefix(path, "/api/user/login/") || strings.HasPrefix(path, "/api/user/passkey/login/")
		if c.Request.Method == http.MethodGet {
			allowed = allowed || path == "/api/status" || path == "/api/option/" || path == "/api/user/self/" || path == "/api/user/self" ||
				(c.FullPath() == "" && !strings.HasPrefix(path, "/api/"))
		}
		if !allowed {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Channel ID maintenance is in progress"})
			return
		}
		c.Next()
	}
}
