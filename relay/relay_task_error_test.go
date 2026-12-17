package relay

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractTaskUpstreamErrorCode(t *testing.T) {
	wrap := func(code, message string) string {
		t.Helper()
		body, err := common.Marshal(map[string]string{"code": code, "message": message})
		require.NoError(t, err)
		return string(body)
	}

	direct := `{"error":{"code":"model_not_found","message":"..."}}`
	persistConflict := `{"code":"persist_failed","error":{"code":"model_not_found"}}`
	oneLayer := wrap("fail_to_fetch_task", direct)
	twoLayers := wrap("fail_to_fetch_task", oneLayer)
	openAIWrapper := `{"error":` + wrap("bad_response_status_code", "status_code=503, "+direct) +
		`,"code":"fail_to_fetch_task","message":"{\"code\":\"access_denied\"}"}`
	mixedWrappers := wrap("fail_to_fetch_task", openAIWrapper)
	maxCode := strings.Repeat("x", 160)

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"direct error object", " \n" + direct + "\t", "model_not_found"},
		{"persistence failure wins over detail code", persistConflict, "persist_failed"},
		{"wrapped persistence failure wins over detail code", wrap("fail_to_fetch_task", persistConflict), "persist_failed"},
		{"detail persistence failure wins regardless of case", `{"code":"model_not_found","error":{"code":"Persist_Failed","type":"invalid_request_error"}}`, "persist_failed"},
		{"wrapper rejection type cannot mask a persistence failure", `{"code":"FAIL_TO_FETCH_TASK","type":"invalid_request_error","message":"{\"code\":\"persist_failed\"}"}`, "persist_failed"},
		{"explicit type with unknown code", `{"error":{"code":"invalid_value","type":"invalid_request_error","message":"bad"}}`, "invalid_request_error"},
		{"explicit type with explicit code", `{"error":{"code":"model_not_found","type":"invalid_request_error","message":"bad"}}`, "model_not_found"},
		{"explicit code keeps its original case", `{"error":{"code":"INVALID_PARAMETER","type":"invalid_request_error"}}`, "INVALID_PARAMETER"},
		{"explicit type without code", `{"error":{"type":"authentication_error"}}`, "authentication_error"},
		{"top level explicit type", `{"code":"invalid_value","type":"permission_error"}`, "permission_error"},
		{"unknown type leaves code intact", `{"error":{"code":"invalid_value","type":"upstream_error"}}`, "invalid_value"},
		{"detail code does not borrow the outer type", `{"type":"invalid_request_error","error":{"code":"invalid_value"}}`, "invalid_value"},
		{"one wrapper", oneLayer, "model_not_found"},
		{"two wrappers", twoLayers, "model_not_found"},
		{"three wrappers stop at second message", wrap("bad_response_status_code", twoLayers), "fail_to_fetch_task"},
		{"status prefix", wrap("bad_response_status_code", `status_code=503, {"error":{"code":"no_available_channel"}}`), "no_available_channel"},
		{"OpenAI wrapper uses error.message", openAIWrapper, "model_not_found"},
		{"mixed wrappers", mixedWrappers, "model_not_found"},
		{"mixed wrappers share depth limit", wrap("fail_to_fetch_task", mixedWrappers), "bad_response_status_code"},
		{"echoed prompt", `{"error":{"code":"internal_error","message":"Echo: {\"error\":{\"code\":\"model_not_found\"}}"}}`, "internal_error"},
		{"non-wrapper with JSON message", wrap("internal_error", direct), "internal_error"},
		{"wrapper with prose", wrap("bad_response_status_code", "Echo: "+direct), "bad_response_status_code"},
		{"wrapper with trailing text", wrap("fail_to_fetch_task", direct+" trailing text"), "fail_to_fetch_task"},
		{"top level code", `{"code":"Task.v1:bad-input_5"}`, "Task.v1:bad-input_5"},
		{"integer code", `{"code":503}`, "503"},
		{"pretty-printed integer retains full precision", `{
			"error": {
				"code": 9007199254740993
			}
		}`, "9007199254740993"},
		{"fractional code", `{"code":5.5}`, ""},
		{"invalid character", `{"code":"access denied"}`, ""},
		{"maximum length", wrap(maxCode, ""), maxCode},
		{"over maximum length", wrap(maxCode+"x", ""), ""},
		{"trailing JSON object", direct + `{}`, ""},
		{"array", "[" + direct + "]", ""},
		{"plain text", "error code: 502", ""},
		{"HTML", "<html>Bad gateway</html>", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, extractTaskUpstreamErrorCode([]byte(tc.body)))
		})
	}
}
