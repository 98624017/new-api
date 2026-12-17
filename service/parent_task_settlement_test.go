package service

import (
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedManagedPendingTask(t *testing.T) *model.Task {
	t.Helper()
	seedManagedBilling(t, 1000)
	seedVideoChannel(t, 1, constant.ChannelTypeSora, "http://mock.test")
	task := makeTask(1, 1, 100, 1, BillingSourceWallet, 0)
	task.TaskID, task.TokenId, task.PrivateData.ManagedToken = "managed-task", 1, true
	task.Platform = constant.TaskPlatformSuno
	task.Progress = "100%"
	task.SubmitTime = 100
	require.NoError(t, model.DB.Create(task).Error)
	setRestoreTokenQuotaOnRefund(t, true)
	require.NoError(t, model.TaskQuotaAccount{UserID: 1, TokenID: 1, TokenKey: model.TokenQuotaKey(1, "session-secret", true)}.Adjust(task.Quota))
	return task
}

func TestManagedTaskQuotaSaturationUsesNativeSettlement(t *testing.T) {
	for _, path := range []string{"poll", "adjustment"} {
		t.Run(path, func(t *testing.T) {
			task := seedManagedPendingTask(t)
			if path == "poll" {
				original := ratio_setting.ModelRatio2JSONString()
				t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(original)) })
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"test-model":3}`))
				result := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: common.MaxQuota}
				stale := *task
				for _, reader := range []*model.Task{task, &stale} {
					require.NoError(t, ApplyVideoTaskResult(context.Background(), &mockAdaptor{}, reader, result, []byte("{}")))
				}
				var saved model.Task
				require.NoError(t, model.DB.First(&saved, task.ID).Error)
				require.NotNil(t, saved.PrivateData.Settlement)
				assert.Equal(t, common.MaxQuota, saved.PrivateData.Settlement.FinalQuota)
			} else {
				quota, clamp := common.QuotaFromFloatChecked(math.Inf(1))
				RecalculateTaskQuota(context.Background(), task, quota, "adjustment", clamp)
			}
			assert.Equal(t, 1000-common.MaxQuota, getUserQuota(t, 1))
			assert.Equal(t, 1000-common.MaxQuota, getTokenRemainQuota(t, 1))
			var logs []model.Log
			require.NoError(t, model.DB.Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, model.LogTypeConsume, logs[0].Type)
			assert.Equal(t, task.TaskID, logs[0].RequestId)
			assert.Equal(t, common.MaxQuota-100, logs[0].Quota)
			var marker struct {
				TaskID string `json:"task_id"`
				Admin  struct {
					Clamp struct {
						Kind string `json:"kind"`
					} `json:"quota_saturation"`
				} `json:"admin_info"`
			}
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &marker))
			assert.Equal(t, task.TaskID, marker.TaskID)
			assert.Equal(t, "overflow", marker.Admin.Clamp.Kind)
		})
	}
}

func TestManagedTaskRollbackBeforeRetryAfterRotation(t *testing.T) {
	task := seedManagedPendingTask(t)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 1).Updates(map[string]any{"key": "replacement", "credential_version": 2}).Error)
	require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_managed_refund BEFORE UPDATE OF remain_quota ON tokens BEGIN SELECT RAISE(ABORT, 'refund fault'); END").Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS fail_managed_refund").Error) })
	result := &relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "failed"}
	require.Error(t, ApplyVideoTaskResult(t.Context(), &mockAdaptor{}, task, result, []byte("{}")))
	assert.Equal(t, 900, getUserQuota(t, 1))
	assert.Equal(t, 900, getTokenRemainQuota(t, 1))
	assert.Zero(t, countLogs(t))
	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_managed_refund").Error)
	retry := model.GetAllUnFinishSyncTasks(1)
	require.Len(t, retry, 1)
	for _, reader := range []*model.Task{retry[0], task} {
		require.NoError(t, ApplyVideoTaskResult(t.Context(), &mockAdaptor{}, reader, result, []byte("{}")))
		require.NotNil(t, reader.PrivateData.Settlement)
		assert.True(t, reader.PrivateData.Settlement.TokenAdjusted)
	}
	assert.Equal(t, 1000, getUserQuota(t, 1))
	assert.Equal(t, 1000, getTokenRemainQuota(t, 1))
	assert.EqualValues(t, 1, countLogs(t))
}

type sunoResultAdaptor struct {
	mockAdaptor
	body string
}

func (a *sunoResultAdaptor) FetchTask(string, string, map[string]any, string) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(a.body))}, nil
}

func TestManagedSunoProgressIsNotASettlementDecision(t *testing.T) {
	task := seedManagedPendingTask(t)
	original := GetTaskAdaptorFunc
	t.Cleanup(func() { GetTaskAdaptorFunc = original })
	adaptor := &sunoResultAdaptor{}
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	for _, status := range []string{"IN_PROGRESS", "FAILURE"} {
		require.True(t, model.HasUnfinishedSyncTasks())
		require.Len(t, model.GetTimedOutUnfinishedTasks(200, 10), 1)
		rows := model.GetAllUnFinishSyncTasks(10)
		require.Len(t, rows, 1)
		adaptor.body = `{"code":"success","data":[{"task_id":"managed-task","status":"` + status + `"}]}`
		require.NoError(t, updateSunoTasks(context.Background(), 1, []string{task.TaskID}, map[string]*model.Task{task.TaskID: rows[0]}))
		if status == model.TaskStatusInProgress {
			assert.Equal(t, 900, getTokenRemainQuota(t, 1))
			assert.Nil(t, rows[0].PrivateData.Settlement)
		}
	}
	assert.False(t, model.HasUnfinishedSyncTasks())
	assert.Empty(t, model.GetTimedOutUnfinishedTasks(200, 10))
	assert.Equal(t, 1000, getTokenRemainQuota(t, 1))
	assert.Equal(t, 1000, getUserQuota(t, 1))
}

func TestSunoResumedProgressCannotRepeatLegacyRefund(t *testing.T) {
	truncate(t)
	setRestoreTokenQuotaOnRefund(t, true)
	seedUser(t, 1, 1000)
	seedToken(t, 1, 1, "legacy-suno", 1000)
	seedVideoChannel(t, 1, constant.ChannelTypeSora, "http://mock.test")
	task := makeTask(1, 1, 100, 1, BillingSourceWallet, 0)
	task.TaskID, task.Platform = "legacy", constant.TaskPlatformSuno
	task.Progress, task.FailReason = "100%", "previously refunded"
	require.NoError(t, model.DB.Create(task).Error)
	original := GetTaskAdaptorFunc
	t.Cleanup(func() { GetTaskAdaptorFunc = original })
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &sunoResultAdaptor{body: `{"code":"success","data":[{"task_id":"legacy","status":"FAILURE","fail_reason":"final"}]}`}
	}
	require.NoError(t, updateSunoTasks(context.Background(), 1, []string{task.TaskID}, map[string]*model.Task{task.TaskID: task}))
	assert.False(t, model.HasUnfinishedSyncTasks())
	assert.Equal(t, 1000, getUserQuota(t, 1))
	assert.Equal(t, 1000, getTokenRemainQuota(t, 1))
}

func TestManagedChannelLookupFailureDoesNotTerminateTasksOrOverwriteAResult(t *testing.T) {
	task := seedManagedPendingTask(t)
	require.NoError(t, model.DB.Where("id = ?", task.ChannelId).Delete(&model.Channel{}).Error)
	regular := seedPollingTask(t, task.ChannelId, "regular", "regular-remote")
	completed := seedPollingTask(t, task.ChannelId, "done", "done-remote")
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", completed.ID).
		Update("status", model.TaskStatusSuccess).Error)
	tasks := map[string]*model.Task{task.TaskID: task, "regular-remote": regular, "done-remote": completed}
	ids := []string{task.TaskID, "regular-remote", "done-remote"}
	require.Error(t, updateVideoTasks(context.Background(), "test", task.ChannelId, ids, tasks))
	require.Error(t, updateSunoTasks(context.Background(), task.ChannelId, ids, tasks))
	for _, check := range []struct {
		id     int64
		status model.TaskStatus
	}{
		{task.ID, task.Status}, {regular.ID, regular.Status}, {completed.ID, model.TaskStatusSuccess},
	} {
		var saved model.Task
		require.NoError(t, model.DB.First(&saved, check.id).Error)
		assert.Equal(t, check.status, saved.Status)
	}
	require.NoError(t, ApplyVideoTaskResult(context.Background(), &mockAdaptor{}, task,
		&relaycommon.TaskInfo{Status: model.TaskStatusFailure}, []byte("{}")))
	assert.Equal(t, 1000, getTokenRemainQuota(t, 1))
}

func TestManagedTaskSettlementAfterRotationAndPause(t *testing.T) {
	for _, tc := range []struct {
		name      string
		restore   bool
		final     int
		wantToken int
	}{
		{"failure", true, 0, 1000},
		{"wallet only refund", false, 0, 900},
		{"partial refund", false, 70, 930},
		{"additional charge", true, 150, 850},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := seedManagedPendingTask(t)
			setRestoreTokenQuotaOnRefund(t, tc.restore)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 1).Updates(map[string]any{
				"key": "rotated", "credential_version": 2, "status": common.TokenStatusDisabled, "managed_status": "paused", "archived": true,
			}).Error)
			stale := *task
			for _, reader := range []*model.Task{task, &stale} {
				if tc.final == 0 {
					require.NoError(t, ApplyVideoTaskResult(context.Background(), &mockAdaptor{}, reader, &relaycommon.TaskInfo{Status: model.TaskStatusFailure}, []byte("{}")))
				} else {
					RecalculateTaskQuota(context.Background(), reader, tc.final, "reprice")
				}
			}
			var token model.Token
			require.NoError(t, model.DB.First(&token, 1).Error)
			assert.Equal(t, 1000-tc.final, getUserQuota(t, 1))
			assert.Equal(t, tc.wantToken, token.RemainQuota)
			assert.Equal(t, common.TokenStatusDisabled, token.Status)
			assert.Equal(t, "rotated", token.Key)
			assert.True(t, token.Archived)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("request_id = ?", task.TaskID).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, 1, logs[0].TokenId)
			if tc.final < 100 {
				assert.Equal(t, model.LogTypeRefund, logs[0].Type)
				assert.Equal(t, 100-tc.final, logs[0].Quota)
			} else {
				assert.Equal(t, model.LogTypeConsume, logs[0].Type)
				assert.Equal(t, tc.final-100, logs[0].Quota)
			}
		})
	}
}
