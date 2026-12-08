package helper

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelMappedHelper(t *testing.T) {
	for _, tc := range []struct {
		name, mapping, origin, want, wantErr string
	}{
		{"empty", "", "a", "a", ""},
		{"missing", `{"b":"c"}`, "a", "a", ""},
		{"chain", `{"a":"b","b":"c"}`, "a", "c", ""},
		{"self", `{"a":"a"}`, "a", "a", ""},
		{"chain_self", `{"a":"b","b":"b"}`, "a", "b", ""},
		{"empty_target", `{"a":""}`, "a", "a", ""},
		{"modifier", `{"a":"b"}`, "a@temperature:0.2", "b", ""},
		{"exact_modifier", `{"a":"b","a@temperature:0.2":"c"}`, "a@temperature:0.2", "c", ""},
		{"cycle", `{"a":"b","b":"a"}`, "a", "", "model_mapping_contains_cycle"},
		{"invalid", `{"a":`, "a", "", "unmarshal_model_mapping_failed"},
		{"wrong_type", `{"a":1}`, "a", "", "unmarshal_model_mapping_failed"},
		{"large_configuration", `{"a":"b","unused":"` + strings.Repeat("x", 70<<10) + `"}`, "a", "b", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 重复调用覆盖解析结果复用，且每次请求独立携带映射状态。
			for range 2 {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Set("model_mapping", tc.mapping)
				info := &relaycommon.RelayInfo{OriginModelName: tc.origin, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tc.origin}}
				req := &dto.GeneralOpenAIRequest{Model: tc.origin}
				err := ModelMappedHelper(c, info, req)
				if tc.wantErr != "" {
					require.EqualError(t, err, tc.wantErr)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, tc.want, info.UpstreamModelName)
				assert.Equal(t, tc.want, req.Model)
			}
		})
	}
}

func TestModelMappedHelperConfigurationChange(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, target := range []string{"first", "second", "first"} {
		c.Set("model_mapping", fmt.Sprintf(`{"a":%q}`, target))
		info := &relaycommon.RelayInfo{OriginModelName: "a", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "a"}}
		require.NoError(t, ModelMappedHelper(c, info, nil))
		assert.Equal(t, target, info.UpstreamModelName)
	}
}

func BenchmarkModelMappedHelper(b *testing.B) {
	gin.SetMode(gin.TestMode)
	for _, size := range []int{0, 16, 256, 1024} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			mapping := make(map[string]string, size)
			for i := range size {
				mapping[fmt.Sprintf("model-%d", i)] = fmt.Sprintf("upstream-%d", i)
			}
			raw, err := common.Marshal(mapping)
			require.NoError(b, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("model_mapping", string(raw))
			info := &relaycommon.RelayInfo{OriginModelName: "model-0", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "model-0"}}
			require.NoError(b, ModelMappedHelper(c, info, nil))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				info.IsModelMapped = false
				info.UpstreamModelName = info.OriginModelName
				if err := ModelMappedHelper(c, info, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
