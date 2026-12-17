package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManagedStreamSettlement(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const usage = "data: " + `{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":0,"total_tokens":12}}` + "\n\n"
	const partial = "data: " + `{"choices":[{"delta":{"content":"hello"}}]}` + "\n\n"
	const finished = "data: " + `{"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	const delta = "data: " + `{"type":"response.output_text.delta","delta":"hello"}` + "\n\n"
	const completed = "data: " + `{"type":"response.completed","response":{"status":"completed"}}` + "\n\n"
	const final = "data: " + `{"type":"response.completed","response":{"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15}}}` + "\n\n"
	const zeroOutput = "data: " + `{"type":"response.completed","response":{"usage":{"input_tokens":12,"output_tokens":0,"total_tokens":12}}}` + "\n\n"
	const chat = "/v1/chat/completions"
	const responses = "/v1/responses"
	for _, tc := range []struct {
		path, name, data string
		interrupted      bool
		quota            int
	}{
		{chat, "read failure before usage", "", true, -1},
		{chat, "read failure after partial output", partial, true, -1},
		{chat, "truncated event stream", partial, false, -1},
		{chat, "finish reason before EOF", finished, false, 8},
		{chat, "final usage before read failure", usage, true, 12},
		{chat, "normal completion without usage", finished + "data: [DONE]\n\n", false, 8},
		{responses, "read failure after partial output", delta, true, -1},
		{responses, "truncated event stream", delta, false, -1},
		{responses, "final usage before read failure", delta + final, true, 15},
		{responses, "final usage with zero output", delta + zeroOutput, true, -1},
		{responses, "completed without usage before failure", delta + completed, true, -1},
		{responses, "normal completion without usage", delta + completed, false, 10},
	} {
		t.Run(strings.TrimPrefix(tc.path, "/v1/")+"/"+tc.name, func(t *testing.T) {
			db := managedRelayDB(t)
			require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "stream-test", Key: "mock"}).Error)
			var ordinary model.Log
			for _, id := range []int{2, 1} {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
				info := &relaycommon.RelayInfo{
					UserId: id, TokenId: id, TokenKey: "testkey", ManagedToken: id == 1, RequestId: "stream-test",
					IsStream: true, RelayFormat: types.RelayFormatOpenAI, OriginModelName: "stream-test",
					RelayMode: relayconstant.RelayModeChatCompletions, StartTime: time.Now(),
					ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, UpstreamModelName: "stream-test"},
					PriceData:   types.PriceData{ModelRatio: 1, CompletionRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
				}
				if id == 2 {
					info.TokenKey = "ordinary-comparison"
				}
				if tc.path == responses {
					info.RelayMode = relayconstant.RelayModeResponses
					info.RelayFormat = types.RelayFormatOpenAIResponses
				}
				info.SetEstimatePromptTokens(8)
				require.Nil(t, service.PreConsumeBilling(ctx, 100, info))
				var body io.Reader = strings.NewReader(tc.data)
				if tc.interrupted {
					body = io.MultiReader(body, iotest.ErrReader(io.ErrUnexpectedEOF))
				}
				got, apiErr := (&openai.Adaptor{}).DoResponse(ctx, &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, info)
				require.Nil(t, apiErr)
				service.PostTextConsumeQuota(ctx, info, got.(*dto.Usage), nil)
				var rows []model.Log
				require.NoError(t, db.Where("type = ? AND token_id = ?", model.LogTypeConsume, id).Find(&rows).Error)
				require.Len(t, rows, 1)
				log := rows[0]
				var token model.Token
				var user model.User
				require.NoError(t, db.First(&token, id).Error)
				require.NoError(t, db.First(&user, id).Error)
				assert.Equal(t, 1000-log.Quota, token.RemainQuota)
				assert.Equal(t, 1000-log.Quota, user.Quota)
				if tc.quota >= 0 {
					assert.Equal(t, tc.quota, log.Quota)
				}
				if id == 2 {
					ordinary = log
					continue
				}
				assert.Equal(t, ordinary.Quota, log.Quota)
				assert.Equal(t, ordinary.PromptTokens, log.PromptTokens)
				assert.Equal(t, ordinary.CompletionTokens, log.CompletionTokens)
			}
		})
	}
}
