package controller

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskChannelSelectionError(t *testing.T) {
	for _, tt := range []struct {
		name       string
		code       types.ErrorCode
		status     int
		wantCode   string
		wantStatus int
	}{
		{"structured error", types.ErrorCodeModelNotFound, http.StatusServiceUnavailable, "model_not_found", http.StatusServiceUnavailable},
		{"empty code", "", http.StatusServiceUnavailable, "get_channel_failed", http.StatusServiceUnavailable},
		{"non-error status", types.ErrorCodeChannelNoAvailableKey, 399, "channel:no_available_key", http.StatusInternalServerError},
		{"out-of-range status", types.ErrorCodeChannelNoAvailableKey, 600, "channel:no_available_key", http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cause := errors.New("channel selection failed")
			channelErr := types.NewErrorWithStatusCode(cause, tt.code, tt.status)

			taskErr := taskChannelSelectionError(channelErr)
			require.NotNil(t, taskErr)
			assert.Equal(t, tt.wantCode, taskErr.Code)
			assert.Equal(t, tt.wantStatus, taskErr.StatusCode)
			assert.True(t, taskErr.LocalError)
			assert.Equal(t, cause.Error(), taskErr.Message)
		})
	}
}

func TestRelayTaskPreservesUpstreamErrorWhenRetryHasNoChannel(t *testing.T) {
	retries, errorLog := common.RetryTimes, constant.ErrorLogEnabled
	autoGroups, prices := setting.AutoGroups2JsonString(), ratio_setting.ModelPrice2JSONString()
	quota := operation_setting.GetQuotaSetting()
	freePreConsume := quota.EnableFreeModelPreConsume
	t.Cleanup(func() {
		common.RetryTimes, constant.ErrorLogEnabled = retries, errorLog
		quota.EnableFreeModelPreConsume = freePreConsume
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	common.RetryTimes, constant.ErrorLogEnabled = 1, false
	quota.EnableFreeModelPreConsume = false
	require.NoError(t, setting.UpdateAutoGroupsByJsonString("[]"))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"retry-video":0}`))

	service.InitHttpClient()
	const upstreamMessage = "bad gateway"
	var submits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		submits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, upstreamMessage)
	}))
	t.Cleanup(upstream.Close)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"retry-video","prompt":"make a video"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "retry-video")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)

	RelayTask(c)

	require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
	var taskErr dto.TaskError
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &taskErr))
	assert.Equal(t, "fail_to_fetch_task", taskErr.Code)
	assert.Equal(t, upstreamMessage, taskErr.Message)
	assert.EqualValues(t, 1, submits.Load())
}
