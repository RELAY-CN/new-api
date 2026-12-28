package controller

import (
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type balanceResponseBody struct {
	io.Reader
	closes int
}

func (body *balanceResponseBody) Close() error {
	body.closes++
	return io.ErrClosedPipe
}

func TestGetResponseBodyClosesOnError(t *testing.T) {
	channel := &model.Channel{}
	client, err := service.GetHttpClientWithProxySettings("", channel.GetSetting())
	require.NoError(t, err)
	transport := client.Transport
	t.Cleanup(func() { client.Transport = transport })
	for _, tc := range []struct {
		name   string
		status int
		reader io.Reader
		want   string
	}{
		{"status", http.StatusTooManyRequests, strings.NewReader("busy"), "status code: 429"},
		{"read", http.StatusOK, iotest.ErrReader(io.ErrUnexpectedEOF), io.ErrUnexpectedEOF.Error()},
		{"close", http.StatusOK, strings.NewReader("ok"), io.ErrClosedPipe.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &balanceResponseBody{Reader: tc.reader}
			client.Transport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: body}, nil
			})
			data, err := GetResponseBody(http.MethodGet, "https://example.org/balance", channel, nil)
			require.EqualError(t, err, tc.want)
			assert.Nil(t, data)
			assert.Equal(t, 1, body.closes)
		})
	}
}

func TestGetDeepSeekBalanceUSD(t *testing.T) {
	tests := []struct {
		name            string
		responseJSON    string
		usdExchangeRate float64
		want            float64
		wantErrContains string
	}{
		{
			name:            "prefers USD when USD precedes CNY",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"12.50"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            12.5,
		},
		{
			name:            "prefers USD when CNY precedes USD",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"},{"currency":"USD","total_balance":"12.50"}]}`,
			usdExchangeRate: 7.3,
			want:            12.5,
		},
		{
			name:            "converts CNY when USD is absent",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "converts CNY when USD balance is zero",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"0.00"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "converts CNY when zero USD follows CNY",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"},{"currency":"USD","total_balance":"0.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "returns zero when USD balance is zero and CNY is absent",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"0.00"}]}`,
			usdExchangeRate: 7.3,
			want:            0,
		},
		{
			name:            "returns error when USD and CNY are absent",
			responseJSON:    `{"balance_infos":[{"currency":"EUR","total_balance":"10.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "currency USD or CNY not found",
		},
		{
			name:            "returns USD parse error instead of falling back to CNY",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"invalid"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "invalid syntax",
		},
		{
			name:            "rejects NaN USD balance",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"NaN"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "USD balance must be finite",
		},
		{
			name:            "rejects negative USD balance",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"-1.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "USD balance must be non-negative",
		},
		{
			name:            "rejects positive infinity CNY balance",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"+Inf"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "CNY balance must be finite",
		},
		{
			name:            "rejects negative CNY balance",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"-7.30"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "CNY balance must be non-negative",
		},
		{
			name:            "returns error for non-positive CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 0,
			wantErrContains: "USD exchange rate must be greater than zero",
		},
		{
			name:            "rejects NaN CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: math.NaN(),
			wantErrContains: "USD exchange rate must be finite",
		},
		{
			name:            "rejects positive infinity CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: math.Inf(1),
			wantErrContains: "USD exchange rate must be finite",
		},
		{
			name:            "rejects CNY conversion overflow",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"1.7976931348623157e+308"}]}`,
			usdExchangeRate: math.SmallestNonzeroFloat64,
			wantErrContains: "converted USD balance must be finite",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var response DeepSeekUsageResponse
			require.NoError(t, common.Unmarshal([]byte(test.responseJSON), &response))

			balance, err := getDeepSeekBalanceUSD(response, test.usdExchangeRate)
			if test.wantErrContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.wantErrContains)
				return
			}

			require.NoError(t, err)
			assert.InDelta(t, test.want, balance, 1e-12)
		})
	}
}

func TestUpdateChannelMoonshotBalance(t *testing.T) {
	setupSub2APIBalanceTest(t)
	client, err := service.GetHttpClientWithProxySettings("", (&model.Channel{}).GetSetting())
	require.NoError(t, err)
	transport := client.Transport
	price, rate := operation_setting.Price, operation_setting.USDExchangeRate
	t.Cleanup(func() {
		client.Transport = transport
		operation_setting.Price, operation_setting.USDExchangeRate = price, rate
	})
	operation_setting.Price = 2
	const china = "https://api.moonshot.cn/v1/users/me/balance"
	for _, tc := range []struct {
		name, baseURL, endpoint string
		data                    string
		rate, want              float64
		wantErr                 string
	}{
		{"default", "", china, `{"available_balance":73}`, 7.3, 10, ""},
		{"international", "https://API.MOONSHOT.AI:443/v1/", "https://API.MOONSHOT.AI:443/v1/users/me/balance", `{"available_balance":12.5}`, 0, 12.5, ""},
		{"proxy", "https://api.moonshot.ai.example/proxy/", "https://api.moonshot.ai.example/proxy/v1/users/me/balance", `{"available_balance":-7.3}`, 7.3, -1, ""},
		{"zero", "https://api.moonshot.cn/v1", china, `{"available_balance":0}`, 7.3, 0, ""},
		{"missing", "", china, `{}`, 7.3, 0, "available_balance"},
		{"null", "", china, `{"available_balance":null}`, 7.3, 0, "available_balance"},
		{"zero rate", "", china, `{"available_balance":73}`, 0, 0, "exchange rate"},
		{"nonfinite rate", "", china, `{"available_balance":73}`, math.NaN(), 0, "exchange rate"},
		{"overflow", "", china, `{"available_balance":73}`, math.SmallestNonzeroFloat64, 0, "finite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.USDExchangeRate = tc.rate
			channel := &model.Channel{Type: constant.ChannelTypeMoonshot, Name: tc.name, Balance: 42}
			if tc.baseURL != "" {
				channel.BaseURL = &tc.baseURL
			}
			require.NoError(t, model.DB.Create(channel).Error)
			client.Transport = emailHTTPTransport(func(req *http.Request) (*http.Response, error) {
				assert.Equal(t, tc.endpoint, req.URL.String())
				body := strings.NewReader(`{"status":true,"code":0,"data":` + tc.data + `}`)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
			})
			result, err := updateChannelBalance(channel)
			var stored model.Channel
			require.NoError(t, model.DB.First(&stored, channel.Id).Error)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Equal(t, 42.0, stored.Balance)
				assert.Zero(t, stored.BalanceUpdatedTime)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, result.Balance)
			assert.Equal(t, tc.want, stored.Balance)
			detail := stored.GetBalanceDetail()
			require.NotNil(t, detail)
			require.NotNil(t, detail.Amount)
			assert.Equal(t, "USD", detail.Currency)
			assert.Equal(t, tc.want, *detail.Amount)
		})
	}
}

func TestUpdateChannelNewAPIBalanceUsesTheSmallerRemainingQuota(t *testing.T) {
	for _, tc := range []struct {
		name    string
		usage   string
		want    float64
		wantErr string
	}{
		{name: "user quota below the key quota", usage: `{"code":true,"data":{"total_available":2000000,"unlimited_quota":false,"user_quota":{"total_available":500000}}}`, want: 0.5},
		{name: "key quota below the user quota", usage: `{"code":true,"data":{"total_available":500000,"unlimited_quota":false,"user_quota":{"total_available":2000000}}}`, want: 0.5},
		{name: "unlimited key uses the user quota", usage: `{"code":true,"data":{"total_available":0,"unlimited_quota":true,"user_quota":{"total_available":3000000}}}`, want: 3},
		{name: "key quota alone without user quota", usage: `{"code":true,"data":{"total_available":1500000,"unlimited_quota":false}}`, want: 1.5},
		{name: "unlimited key without user quota", usage: `{"code":true,"data":{"total_available":0,"unlimited_quota":true}}`, wantErr: "Allow querying user quota"},
		{name: "upstream rejects the key", usage: `{"success":false,"message":"invalid token"}`, wantErr: "invalid token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSub2APIBalanceTest(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/usage/token/":
					assert.Equal(t, "Bearer sk-upstream", r.Header.Get("Authorization"))
					_, _ = w.Write([]byte(tc.usage))
				case "/api/status":
					assert.Empty(t, r.Header.Get("Authorization"), "the key is not sent to the public status endpoint")
					_, _ = w.Write([]byte(`{"success":true,"data":{"quota_per_unit":1000000}}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			baseURL := server.URL + "/"
			channel := &model.Channel{Type: constant.ChannelTypeNewAPI, BaseURL: &baseURL, Key: "sk-upstream", Name: "new-api-upstream"}
			require.NoError(t, model.DB.Create(channel).Error)

			result, err := updateChannelBalance(channel)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.InDelta(t, tc.want, result.Balance, 1e-9)
			assert.InDelta(t, tc.want, channel.Balance, 1e-9)
		})
	}
}
