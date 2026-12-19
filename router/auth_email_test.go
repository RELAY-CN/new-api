package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type authEmailTransport func(*http.Request) (*http.Response, error)

func (f authEmailTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPublicEmailDeliveryRequiresEnabledFlow(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })
	setupRelayRouterTestDB(t)
	const newEmail, existingEmail = "new@example.org", "existing@example.org"
	require.NoError(t, model.DB.Create(&model.User{
		Username: "existing", Email: existingEmail, Status: common.UserStatusEnabled,
	}).Error)

	previousRegister, previousPasswordRegister := common.RegisterEnabled, common.PasswordRegisterEnabled
	previousEmail, previousLogin := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	previousOptions, previousTransport := common.OptionMap, http.DefaultTransport
	previousRedis, previousRDB := common.RedisEnabled, common.RDB
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled = previousRegister, previousPasswordRegister
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = previousEmail, previousLogin
		common.OptionMap, http.DefaultTransport = previousOptions, previousTransport
		common.RedisEnabled, common.RDB = previousRedis, previousRDB
		_ = client.Close()
	})
	common.RedisEnabled, common.RDB = true, client
	common.OptionMap = map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.org"}
	engine := gin.New()
	SetApiRouter(engine)

	for _, tc := range []struct {
		name, path string
		disable    *bool
		send       bool
	}{
		{name: "registration disabled", path: "/api/verification", disable: &common.RegisterEnabled},
		{name: "password registration disabled", path: "/api/verification", disable: &common.PasswordRegisterEnabled},
		{name: "email verification disabled", path: "/api/verification", disable: &common.EmailVerificationEnabled},
		{name: "password login disabled", path: "/api/reset_password", disable: &common.PasswordLoginEnabled},
		{name: "registration request", path: "/api/verification", send: true},
		{name: "reset request", path: "/api/reset_password", send: true},
		{name: "registration without password login", path: "/api/verification", disable: &common.PasswordLoginEnabled, send: true},
		{name: "reset with registration closed", path: "/api/reset_password", disable: &common.RegisterEnabled, send: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server.FlushAll()
			common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
			common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
			if tc.disable != nil {
				*tc.disable = false
			}
			email, purpose := newEmail, common.EmailVerificationPurpose
			if tc.path == "/api/reset_password" {
				email, purpose = existingEmail, common.PasswordResetPurpose
			}
			common.RegisterVerificationCodeWithKey(email, "previous", purpose)
			t.Cleanup(func() { common.DeleteKey(email, purpose) })
			var recipients []string
			http.DefaultTransport = authEmailTransport(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, `{"success":true}`
				switch req.URL.Host {
				case "api.resend.com":
					var mail struct{ To []string }
					if err := common.DecodeJson(req.Body, &mail); err != nil {
						return nil, err
					}
					recipients = append(recipients, mail.To...)
					body = `{"id":"test-email"}`
				default:
					t.Fatalf("unexpected request to %s", req.URL.Host)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path+"?email="+email, nil)
			engine.ServeHTTP(rec, req)
			require.NoError(t, controller.WaitForAccountEmails(t.Context()))
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
			var result struct{ Success bool }
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
			assert.Equal(t, tc.send, result.Success, rec.Body.String())
			if tc.send {
				assert.Equal(t, []string{email}, recipients)
			} else {
				assert.Empty(t, recipients)
				assert.True(t, common.VerifyCodeWithKey(email, "previous", purpose), "a rejected request must not replace an existing code")
			}
		})
	}

	t.Run("reset requests share the email cooldown even for unknown addresses", func(t *testing.T) {
		server.FlushAll()
		common.PasswordLoginEnabled = true
		http.DefaultTransport = authEmailTransport(func(req *http.Request) (*http.Response, error) {
			t.Errorf("unexpected request to %s for unknown address", req.URL.Host)
			return nil, assert.AnError
		})
		for _, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+newEmail, nil))
			require.NoError(t, controller.WaitForAccountEmails(t.Context()))
			require.Equal(t, want, rec.Code)
			if want == http.StatusOK {
				assert.JSONEq(t, `{"success":true,"message":""}`, rec.Body.String())
			}
		}
	})
}
