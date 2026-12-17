package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelKeySessionUserErrors(t *testing.T) {
	router, root := channelKeyTwoFactorFixture(t)
	browser := newChannelKeyTestBrowser(t, router, root.Id)
	checkDenial := func(t *testing.T, wantStatus int) {
		t.Helper()
		verification := browser.verify("123456", 41)
		assert.Equal(t, wantStatus, verification.status)
		assert.False(t, verification.Success)
		assert.Empty(t, verification.Data.Proof)

		read := browser.post("/channel/41/key", nil, "")
		assert.Equal(t, wantStatus, read.status)
		assert.False(t, read.Success)
		assert.Empty(t, read.Data.Key)
	}

	checkDenial(t, http.StatusUnauthorized)
	require.True(t, browser.post("/login", nil, "").Success)
	t.Run("unavailable user database", func(t *testing.T) {
		db := openTokenControllerTestDB(t)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
		checkDenial(t, http.StatusServiceUnavailable)
	})
	// The same browser can resume verification once the user database is back.
	require.Equal(t, "VERIFICATION_REQUIRED", browser.post("/channel/41/key", nil, "").Code)

	require.NoError(t, model.DB.Model(root).Update("status", common.UserStatusDisabled).Error)
	checkDenial(t, http.StatusForbidden)

	require.NoError(t, model.DB.Delete(root).Error)
	checkDenial(t, http.StatusUnauthorized)
}
