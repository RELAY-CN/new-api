package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadFileSourceBase64CacheIdentity(t *testing.T) {
	const mimeType = "application/octet-stream"
	first := strings.Repeat("A", 128) + "AAAA"
	for _, tt := range []struct {
		name      string
		data      string
		mime      string
		wantReuse bool
		wantError bool
	}{
		{name: "same prefix and size with different contents", data: strings.Repeat("A", 128) + "BBBB", mime: mimeType},
		{name: "same contents reuse cache", data: first, mime: mimeType, wantReuse: true},
		{name: "different MIME keeps its type", data: first, mime: "audio/wav"},
		{name: "invalid suffix cannot reuse valid data", data: strings.Repeat("A", 128) + "!!!!", mime: mimeType, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			t.Cleanup(func() { CleanupFileSources(c) })
			source := types.NewBase64FileSource(first, mimeType)
			data, mime, err := GetBase64Data(c, source)
			require.NoError(t, err)
			assert.Equal(t, first, data)
			assert.Equal(t, mimeType, mime)

			other := types.NewBase64FileSource(tt.data, tt.mime)
			data, mime, err = GetBase64Data(c, other)
			if tt.wantError {
				require.ErrorContains(t, err, "failed to decode base64 data")
				assert.False(t, other.HasCache())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.data, data)
			assert.Equal(t, tt.mime, mime)
			assert.Equal(t, int64(99), other.GetCache().Size)
			if tt.wantReuse {
				assert.Same(t, source.GetCache(), other.GetCache())
			} else {
				assert.NotSame(t, source.GetCache(), other.GetCache())
			}
		})
	}
}
