package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskSettlementRollbackAndReplay(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       string
		actual       int
		delta        int
		subscription bool
	}{
		{"failed", model.TaskStatusFailure, 0, -12, false},
		{"discount", model.TaskStatusSuccess, 7, -5, false},
		{"additional", model.TaskStatusSuccess, 16, 4, false},
		{"subscription", model.TaskStatusFailure, 0, -12, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			setRestoreTokenQuotaOnRefund(t, tc.status == model.TaskStatusFailure)
			seedUser(t, 1, 88)
			seedToken(t, 1, 1, "task-token", 88)
			seedChannel(t, 1)
			task := makeTask(1, 1, 12, 1, BillingSourceWallet, 0)
			task.TokenId = 1
			if tc.subscription {
				seedSubscription(t, 1, 1, 100, 12)
				task.PrivateData.BillingSource, task.PrivateData.SubscriptionId = BillingSourceSubscription, 1
			}
			require.NoError(t, model.DB.Create(task).Error)
			stale := *task
			apply := func(row *model.Task) error {
				return ApplyVideoTaskResult(t.Context(), &mockAdaptor{adjustReturn: tc.actual}, row,
					&relaycommon.TaskInfo{Status: tc.status, Reason: "provider failure"}, []byte("{}"))
			}
			require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_task_credit BEFORE UPDATE ON tokens BEGIN SELECT RAISE(ABORT, 'token fault'); END").Error)
			t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS fail_task_credit").Error) })
			require.Error(t, apply(task))
			assert.Equal(t, 88, getUserQuota(t, 1))
			if tc.subscription {
				assert.EqualValues(t, 12, getSubscriptionUsed(t, 1))
			}
			assert.Equal(t, 88, getTokenRemainQuota(t, 1))
			assert.Zero(t, countLogs(t))
			require.NoError(t, model.DB.Exec("DROP TRIGGER fail_task_credit").Error)

			rows := model.GetAllUnFinishSyncTasks(1)
			require.Len(t, rows, 1)
			require.NoError(t, apply(rows[0]))
			require.NoError(t, apply(&stale))
			assert.EqualValues(t, tc.status, stale.Status)
			assert.Empty(t, model.GetAllUnFinishSyncTasks(1))
			if tc.subscription {
				assert.Equal(t, 88, getUserQuota(t, 1))
				assert.Zero(t, getSubscriptionUsed(t, 1))
			} else {
				assert.Equal(t, 88-tc.delta, getUserQuota(t, 1))
			}
			assert.Equal(t, 88-tc.delta, getTokenRemainQuota(t, 1))
			assert.EqualValues(t, 1, countLogs(t))
			if tc.actual > 0 {
				assert.Equal(t, tc.actual, stale.Quota)
			}
		})
	}
}

func TestTaskSettlementFixedPriceVideoReceipt(t *testing.T) {
	truncate(t)
	seedUser(t, 1, 900)
	seedToken(t, 1, 1, "fixed-video", 900)
	seedChannel(t, 1)
	task := makeTask(1, 1, 100, 1, BillingSourceWallet, 0)
	task.TokenId = 1
	task.PrivateData.BillingContext.PerCallBilling = true
	require.NoError(t, model.DB.Create(task).Error)
	stale := *task
	success := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: "https://result.example.test/video"}
	apply := func(reader *model.Task, result *relaycommon.TaskInfo) error {
		return ApplyVideoTaskResult(t.Context(), &mockAdaptor{adjustReturn: 77}, reader, result, []byte("{}"))
	}

	// 写入失败时不得留下伪回执。重试成功后，迟到的失败结果也只能读回获胜者。
	require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_fixed BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT, 'task fault'); END").Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS fail_fixed").Error) })
	require.Error(t, apply(task, success))
	assert.EqualValues(t, model.TaskStatusInProgress, task.Status)
	assert.Nil(t, task.PrivateData.Settlement)
	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_fixed").Error)
	require.NoError(t, apply(task, success))
	require.NoError(t, apply(&stale, &relaycommon.TaskInfo{Status: model.TaskStatusFailure}))
	require.NoError(t, apply(task, success))
	var saved model.Task
	require.NoError(t, model.DB.First(&saved, task.ID).Error)
	for _, record := range []*model.Task{task, &stale, &saved} {
		assert.EqualValues(t, model.TaskStatusSuccess, record.Status)
		assert.Equal(t, 100, record.Quota)
		assert.Equal(t, &model.TaskSettlement{OriginalQuota: 100, FinalQuota: 100}, record.PrivateData.Settlement)
		assert.Equal(t, success.Url, record.PrivateData.ResultURL)
	}
	var user model.User
	var channel model.Channel
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.NoError(t, model.DB.First(&channel, 1).Error)
	assert.Equal(t, 900, user.Quota)
	assert.Zero(t, user.UsedQuota)
	assert.Zero(t, user.RequestCount)
	assert.Zero(t, channel.UsedQuota)
	assert.Equal(t, 900, getTokenRemainQuota(t, 1))
	assert.Zero(t, countLogs(t))
}

func TestTaskSettlementTimeoutCommitsBeforeBatchFlush(t *testing.T) {
	truncate(t)
	setRestoreTokenQuotaOnRefund(t, true)
	beforeBatch, beforeTimeout := common.BatchUpdateEnabled, constant.TaskTimeoutMinutes
	common.BatchUpdateEnabled, constant.TaskTimeoutMinutes = true, 1
	t.Cleanup(func() { common.BatchUpdateEnabled, constant.TaskTimeoutMinutes = beforeBatch, beforeTimeout })
	seedUser(t, 1, 88)
	seedToken(t, 1, 1, "exhausted", 0)
	_, err := model.ValidateUserToken("exhausted")
	require.ErrorIs(t, err, model.ErrTokenInvalid)
	task := makeTask(1, 1, 12, 1, BillingSourceWallet, 0)
	task.SubmitTime = time.Now().Add(-time.Hour).Unix()
	require.NoError(t, model.DB.Create(task).Error)
	sweepTimedOutTasks(context.Background())
	sweepTimedOutTasks(context.Background())
	assert.Equal(t, 100, getUserQuota(t, 1))
	assert.Equal(t, 12, getTokenRemainQuota(t, 1))
	_, err = model.ValidateUserToken("exhausted")
	require.NoError(t, err)
	assert.EqualValues(t, 1, countLogs(t))
}

func TestTaskSettlementMissingRowCannotFinishOtherTasks(t *testing.T) {
	truncate(t)
	saved := seedPollingTask(t, 1, "persisted", "provider")
	unsaved := makeTask(1, 1, 0, 0, BillingSourceWallet, 0)
	err := ApplyVideoTaskResult(t.Context(), &mockAdaptor{}, unsaved, &relaycommon.TaskInfo{Status: model.TaskStatusFailure}, []byte("{}"))
	require.Error(t, err)
	var current model.Task
	require.NoError(t, model.DB.First(&current, saved.ID).Error)
	assert.Equal(t, saved.Status, current.Status)
	assert.Equal(t, saved.TaskID, current.TaskID)
	assert.Zero(t, countLogs(t))
}

func TestTaskSettlementRejectsForeignFunding(t *testing.T) {
	for _, source := range []string{BillingSourceSubscription, BillingSourceWallet} {
		t.Run(source, func(t *testing.T) {
			truncate(t)
			setRestoreTokenQuotaOnRefund(t, true)
			seedUser(t, 1, 88)
			seedToken(t, 2, 2, "foreign", 88)
			seedSubscription(t, 2, 2, 100, 12)
			task := makeTask(1, 1, 12, 2, source, 0)
			if source == BillingSourceSubscription {
				task.PrivateData.TokenId = 0
				task.PrivateData.SubscriptionId = 2
			}
			require.NoError(t, model.DB.Create(task).Error)
			require.Error(t, ApplyVideoTaskResult(t.Context(), &mockAdaptor{}, task, &relaycommon.TaskInfo{Status: model.TaskStatusFailure}, []byte("{}")))
			assert.Equal(t, 88, getUserQuota(t, 1))
			assert.Equal(t, 88, getTokenRemainQuota(t, 2))
			assert.EqualValues(t, 12, getSubscriptionUsed(t, 2))
			assert.Zero(t, countLogs(t))
			assert.Len(t, model.GetAllUnFinishSyncTasks(1), 1)
		})
	}
}

type settlementChannelAdaptor struct {
	mockAdaptor
	url string
}

func (a *settlementChannelAdaptor) FetchTask(baseURL, _ string, _ map[string]any, _ string) (*http.Response, error) {
	a.url = baseURL
	return (&sunoResultAdaptor{body: "{}"}).FetchTask("", "", nil, "")
}

func (a *settlementChannelAdaptor) ParseTaskResult([]byte) (*relaycommon.TaskInfo, error) {
	status := model.TaskStatusSuccess
	if a.url == "https://failed.test" {
		status = model.TaskStatusFailure
	}
	return &relaycommon.TaskInfo{Status: status}, nil
}

func TestTaskSettlementSeparatesSameUpstreamIDByChannel(t *testing.T) {
	truncate(t)
	setRestoreTokenQuotaOnRefund(t, true)
	seedUser(t, 1, 76)
	seedToken(t, 1, 1, "first-token", 38)
	seedToken(t, 2, 1, "second-token", 38)
	seedVideoChannel(t, 1, constant.ChannelTypeSora, "https://failed.test")
	seedVideoChannel(t, 2, constant.ChannelTypeSora, "https://success.test")
	for i, id := range []string{"first", "second"} {
		task := makeTask(1, i+1, 12, i+1, BillingSourceWallet, 0)
		task.TaskID, task.TokenId, task.Platform = id, i+1, "test"
		task.PrivateData.UpstreamTaskID = "same-upstream-id"
		task.SubmitTime = time.Now().Unix()
		require.NoError(t, model.DB.Create(task).Error)
	}
	previous, limit := GetTaskAdaptorFunc, constant.TaskQueryLimit
	t.Cleanup(func() { GetTaskAdaptorFunc, constant.TaskQueryLimit = previous, limit })
	constant.TaskQueryLimit = 10
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return &settlementChannelAdaptor{} }
	RunTaskPollingOnce(t.Context(), nil)
	var tasks []model.Task
	require.NoError(t, model.DB.Order("id").Find(&tasks).Error)
	require.Len(t, tasks, 2)
	assert.EqualValues(t, model.TaskStatusFailure, tasks[0].Status)
	assert.EqualValues(t, model.TaskStatusSuccess, tasks[1].Status)
	assert.Equal(t, 88, getUserQuota(t, 1))
	assert.Equal(t, 50, getTokenRemainQuota(t, 1))
	assert.Equal(t, 38, getTokenRemainQuota(t, 2))
	assert.EqualValues(t, 1, countLogs(t))
}

func TestTaskSettlementSunoContinuesAfterOneCreditFails(t *testing.T) {
	truncate(t)
	setRestoreTokenQuotaOnRefund(t, true)
	seedUser(t, 1, 76)
	seedToken(t, 1, 1, "first", 38)
	seedToken(t, 2, 1, "second", 38)
	seedVideoChannel(t, 1, constant.ChannelTypeSora, "https://suno.test")
	tasks := map[string]*model.Task{}
	for i, id := range []string{"one", "two"} {
		task := makeTask(1, 1, 12, i+1, BillingSourceWallet, 0)
		task.TaskID, task.Platform = id, constant.TaskPlatformSuno
		require.NoError(t, model.DB.Create(task).Error)
		tasks[id] = task
	}
	previous := GetTaskAdaptorFunc
	t.Cleanup(func() { GetTaskAdaptorFunc = previous })
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &sunoResultAdaptor{body: `{"code":"success","data":[{"task_id":"one","status":"FAILURE","fail_reason":"failed"},{"task_id":"two","status":"IN_PROGRESS","fail_reason":"rejected"}]}`}
	}
	require.NoError(t, model.DB.Exec("CREATE TRIGGER fail_one BEFORE UPDATE ON tokens WHEN OLD.id=1 BEGIN SELECT RAISE(ABORT, 'forced'); END").Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS fail_one").Error) })
	ids := []string{"one", "two"}
	require.Error(t, updateSunoTasks(t.Context(), 1, ids, tasks))
	assert.Equal(t, 88, getUserQuota(t, 1))
	assert.Equal(t, 38, getTokenRemainQuota(t, 1))
	assert.Equal(t, 50, getTokenRemainQuota(t, 2))
	assert.EqualValues(t, model.TaskStatusFailure, tasks["two"].Status)
	assert.Equal(t, "rejected", tasks["two"].FailReason)
	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_one").Error)
	require.NoError(t, updateSunoTasks(t.Context(), 1, ids, tasks))
	assert.Equal(t, 100, getUserQuota(t, 1))
	assert.Equal(t, 50, getTokenRemainQuota(t, 1))
	assert.Equal(t, 50, getTokenRemainQuota(t, 2))
	assert.EqualValues(t, 2, countLogs(t))
}

func TestTaskSettlementLateRefundPreservesAccess(t *testing.T) {
	for _, state := range []string{"deleted", "disabled", "expired", "replaced"} {
		t.Run(state, func(t *testing.T) {
			truncate(t)
			setRestoreTokenQuotaOnRefund(t, true)
			seedUser(t, 1, 88)
			seedToken(t, 1, 1, "original-key", 0)
			task := makeTask(1, 1, 12, 1, BillingSourceWallet, 0)
			require.NoError(t, model.DB.Create(task).Error)
			var tok model.Token
			require.NoError(t, model.DB.First(&tok, 1).Error)
			switch state {
			case "deleted":
				require.NoError(t, model.DB.Delete(&tok).Error)
			case "disabled":
				require.NoError(t, model.DB.Model(&tok).Update("status", common.TokenStatusDisabled).Error)
			case "expired":
				require.NoError(t, model.DB.Model(&tok).Updates(map[string]any{"status": common.TokenStatusExhausted, "expired_time": 100}).Error)
			case "replaced":
				require.NoError(t, model.DB.Model(&tok).Update("key", "new-key").Error)
			}
			require.NoError(t, ApplyVideoTaskResult(t.Context(), &mockAdaptor{}, task, &relaycommon.TaskInfo{Status: model.TaskStatusFailure}, []byte("{}")))
			assert.Equal(t, 100, getUserQuota(t, 1))
			require.NotNil(t, task.PrivateData.Settlement)
			assert.Equal(t, state == "deleted", task.PrivateData.Settlement.TokenMissing)
			if state != "deleted" {
				assert.Equal(t, 12, getTokenRemainQuota(t, 1))
			}
			_, err := model.ValidateUserToken("original-key")
			assert.Error(t, err)
			if state == "replaced" {
				_, err = model.ValidateUserToken("new-key")
				require.NoError(t, err)
			}
		})
	}
}
