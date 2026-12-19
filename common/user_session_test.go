package common

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionSecretPersistsAcrossStarts(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("SESSION_SECRET", "")

	// 同一数据目录首次并发启动时，所有进程必须使用同一把密钥。
	var keys [4]string
	var errs [len(keys)]error
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() { keys[i], errs[i] = loadSessionSecret(SQLitePath) })
	}
	wg.Wait()
	for i := range keys {
		require.NoError(t, errs[i])
		require.NotEmpty(t, keys[i])
		assert.True(t, keys[i] == keys[0])
	}
	again, err := loadSessionSecret(SQLitePath)
	require.NoError(t, err)
	assert.True(t, again == keys[0])
	path := filepath.Join(root, "one-api.db")
	uriPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		uriPath = "/" + uriPath
	}
	for _, name := range []string{"one-api.db", path, "file://" + uriPath, "file://localhost" + uriPath + "?mode=rwc"} {
		key, err := loadSessionSecret(name)
		require.NoError(t, err, name)
		assert.True(t, key == again, name)
	}

	dir := t.TempDir()
	db := filepath.Join(dir, "instance.db")
	other, err := loadSessionSecret("file:" + db + "?mode=rwc")
	require.NoError(t, err)
	assert.False(t, other == again)
	reopened, err := loadSessionSecret(db)
	require.NoError(t, err)
	assert.True(t, other == reopened)

	file := filepath.Join(dir, "data", "instance.db.session.key")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		require.NoError(t, err)
		assert.Zero(t, info.Mode().Perm()&0o077)
		require.NoError(t, os.Chmod(file, 0o644))
		_, err = loadSessionSecret(db)
		require.Error(t, err)
		require.NoError(t, os.Chmod(file, 0o600))
	}
	require.NoError(t, os.WriteFile(file, []byte("truncated"), 0o600))
	_, err = loadSessionSecret(db)
	require.Error(t, err)
	contents, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "truncated", string(contents))

	t.Setenv("SESSION_SECRET", again)
	explicit, err := loadSessionSecret(db)
	require.NoError(t, err)
	assert.True(t, explicit == again)
	t.Setenv("SESSION_SECRET", "random_string")
	_, err = loadSessionSecret(db)
	require.Error(t, err)
}

func TestInitUserSessionSettingsUsesPositiveFallbacksAndClampsWindow(t *testing.T) {
	previousActiveLimit := UserSessionActiveLimit
	previousIssuanceLimit := UserSessionIssuanceLimit
	previousIssuanceWindow := UserSessionIssuanceWindowSeconds
	previousRevokedRetention := UserSessionRevokedRetentionDays
	previousAlertThreshold := UserSessionHourlyAlertThreshold
	t.Cleanup(func() {
		UserSessionActiveLimit = previousActiveLimit
		UserSessionIssuanceLimit = previousIssuanceLimit
		UserSessionIssuanceWindowSeconds = previousIssuanceWindow
		UserSessionRevokedRetentionDays = previousRevokedRetention
		UserSessionHourlyAlertThreshold = previousAlertThreshold
	})

	t.Setenv("USER_SESSION_ACTIVE_LIMIT", "0")
	t.Setenv("USER_SESSION_ISSUANCE_LIMIT", "-2")
	t.Setenv("USER_SESSION_ISSUANCE_WINDOW_SECONDS", "invalid")
	t.Setenv("USER_SESSION_REVOKED_RETENTION_DAYS", "0")
	t.Setenv("USER_SESSION_HOURLY_ALERT_THRESHOLD", "-1")
	initUserSessionSettings()

	assert.Equal(t, DefaultUserSessionActiveLimit, UserSessionActiveLimit)
	assert.Equal(t, DefaultUserSessionIssuanceLimit, UserSessionIssuanceLimit)
	assert.Equal(t, int64(DefaultUserSessionIssuanceWindowSeconds), UserSessionIssuanceWindowSeconds)
	assert.Equal(t, DefaultUserSessionRevokedRetentionDays, UserSessionRevokedRetentionDays)
	assert.Equal(t, DefaultUserSessionHourlyAlertThreshold, UserSessionHourlyAlertThreshold)

	t.Setenv("USER_SESSION_ACTIVE_LIMIT", "12")
	t.Setenv("USER_SESSION_ISSUANCE_LIMIT", "34")
	t.Setenv("USER_SESSION_ISSUANCE_WINDOW_SECONDS", "172800")
	t.Setenv("USER_SESSION_REVOKED_RETENTION_DAYS", "1")
	t.Setenv("USER_SESSION_HOURLY_ALERT_THRESHOLD", "56")
	initUserSessionSettings()

	assert.Equal(t, 12, UserSessionActiveLimit)
	assert.Equal(t, 34, UserSessionIssuanceLimit)
	assert.Equal(t, int64(24*60*60), UserSessionIssuanceWindowSeconds)
	assert.Equal(t, 1, UserSessionRevokedRetentionDays)
	assert.Equal(t, 56, UserSessionHourlyAlertThreshold)

	t.Setenv("USER_SESSION_ISSUANCE_WINDOW_SECONDS", "43200")
	initUserSessionSettings()
	assert.Equal(t, int64(12*60*60), UserSessionIssuanceWindowSeconds, "a window below retention remains unchanged")

	t.Setenv("USER_SESSION_ISSUANCE_WINDOW_SECONDS", "86400")
	initUserSessionSettings()
	assert.Equal(t, int64(24*60*60), UserSessionIssuanceWindowSeconds, "a window equal to retention remains unchanged")

	t.Setenv("USER_SESSION_REVOKED_RETENTION_DAYS", "9223372036854775807")
	initUserSessionSettings()
	assert.Equal(t, DefaultUserSessionRevokedRetentionDays, UserSessionRevokedRetentionDays)
}
