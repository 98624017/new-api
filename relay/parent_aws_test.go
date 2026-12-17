package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/aws"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type bedrockTransport struct {
	status int
	body   string
	calls  int
}

func (s *bedrockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls++
	header := http.Header{"Content-Type": {"application/json"}}
	if strings.HasSuffix(req.URL.Path, "/invoke-with-response-stream") {
		header.Set("Content-Type", "application/vnd.amazon.eventstream")
	}
	if s.status == http.StatusTemporaryRedirect {
		header.Set("Location", "/unexpected")
	}
	return &http.Response{StatusCode: s.status, Header: header, Body: io.NopCloser(strings.NewReader(s.body)), Request: req}, nil
}

func TestManagedBedrockDispatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		stream bool
	}{
		{"invalid success body", 200, "{", false},
		{"broken event stream", 200, "{", true},
		{"redirect", 307, "", false},
		{"service interruption", 503, `{"__type":"ServiceUnavailableException"}`, false},
		{"execution timeout", 408, `{"__type":"ModelTimeoutException"}`, false},
		{"validation rejected", 400, `{"__type":"ValidationException","message":"invalid input"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service.InitHttpClient()
			client := service.GetHttpClient()
			original := client.Transport
			t.Cleanup(func() { client.Transport = original })
			var ordinaryStatus, ordinaryCalls int
			for _, managed := range []bool{false, true} {
				stub := &bedrockTransport{status: tc.status, body: tc.body}
				client.Transport = stub
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				info := &relaycommon.RelayInfo{
					IsStream:    tc.stream,
					ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "mock|mock|us-east-1", UpstreamModelName: "anthropic.claude-v2"},
					UserId:      1, TokenId: 1, TokenKey: "testkey", OriginModelName: "claude-v2", RequestId: "bedrock-test", ManagedToken: managed,
				}
				a := &aws.Adaptor{ClientMode: aws.ClientModeAKSK}
				_, err := a.DoRequest(ctx, info, strings.NewReader(`{"messages":[{"role":"user","content":"test"}],"max_tokens":20}`))
				require.NoError(t, err)
				_, failure := a.DoResponse(ctx, nil, info)
				status := 200
				if failure != nil {
					status = failure.StatusCode
				}
				require.Positive(t, stub.calls)
				if !managed {
					ordinaryStatus, ordinaryCalls = status, stub.calls
					continue
				}
				assert.Equal(t, ordinaryStatus, status)
				assert.Equal(t, ordinaryCalls, stub.calls)
			}
		})
	}
}
