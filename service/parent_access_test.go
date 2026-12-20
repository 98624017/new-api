package service

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type parentTransport func(*http.Request) (*http.Response, error)

func (f parentTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func parentServiceResponse(body string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestParentSyncDedicatedEmailGroup(t *testing.T) {
	t.Setenv("PARENT_CF_ACCOUNT_ID", "isolated")
	t.Setenv("PARENT_CF_GROUP_ID", "testgroup")
	t.Setenv("PARENT_CF_GROUP_NAME", "test")
	t.Setenv("PARENT_CF_ACCESS_TOKEN", "synthetic")
	existing := `{"success":true,"result":{"id":"testgroup","name":"test","include":[{"email":{"email":"old@example.com"}}]}}`
	updated := `{"success":true,"result":{"id":"testgroup","name":"test","include":[{"email":{"email":"a@example.com"}}]}}`
	for _, tc := range []struct {
		name          string
		before, after string
		requests      int
		wantErr       bool
	}{
		{"confirmed", existing, updated, 3, false},
		{"read back stale", existing, existing, 3, true},
		{"reject broad rules", strings.Replace(existing, `"email":{"email":"old@example.com"}`, `"everyone":{}`, 1), updated, 1, true},
		{"reject default group", strings.Replace(existing, `"id":"testgroup"`, `"id":"testgroup","is_default":true`, 1), updated, 1, true},
		{"already synced", updated, updated, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := NewParentAccessClient()
			client.httpClient.Transport = parentTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, "api.cloudflare.com", r.URL.Host)
				require.Equal(t, "Bearer synthetic", r.Header.Get("Authorization"))
				if calls == 1 {
					return parentServiceResponse(tc.before)
				}
				if calls == 2 {
					require.Equal(t, "PUT", r.Method)
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					assert.JSONEq(t, `{"name":"test","include":[{"email":{"email":"a@example.com"}}],"require":[],"exclude":[]}`, string(body))
					return parentServiceResponse(updated)
				}
				return parentServiceResponse(tc.after)
			})
			err := client.replaceEmails(context.Background(), []string{"a@example.com"})
			if tc.wantErr {
				require.ErrorIs(t, err, ErrParentSync)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.requests, calls)
		})
	}
}

func TestParentSyncLastEmailRemoved(t *testing.T) {
	t.Setenv("PARENT_CF_ACCOUNT_ID", "isolated")
	t.Setenv("PARENT_CF_GROUP_ID", "testgroup")
	t.Setenv("PARENT_CF_GROUP_NAME", "test")
	t.Setenv("PARENT_CF_ACCESS_TOKEN", "synthetic")
	client := NewParentAccessClient()
	current := "old@example.com"
	writes := 0
	client.httpClient.Transport = parentTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			writes++
			var group parentGroup
			require.NoError(t, common.DecodeJson(r.Body, &group))
			require.Len(t, group.Include, 1)
			current = group.Include[0]["email"]["email"]
		}
		return parentServiceResponse(`{"success":true,"result":{"id":"testgroup","name":"test","include":[{"email":{"email":"` + current + `"}}]}}`)
	})
	require.NoError(t, client.replaceEmails(context.Background(), nil))
	assert.Equal(t, "no-agents@xinbao.invalid", current)
	require.NoError(t, client.replaceEmails(context.Background(), nil))
	assert.Equal(t, 1, writes)
	require.NoError(t, client.replaceEmails(context.Background(), []string{"new@example.com"}))
	assert.Equal(t, "new@example.com", current)
	assert.Equal(t, 2, writes)
}

func TestParentSyncConsoleSignedChannels(t *testing.T) {
	secret := strings.Repeat("x", 32)
	t.Setenv("PARENT_CONSOLE_ORIGIN", "https://console.xinbao-ai.com")
	t.Setenv("PARENT_CONSOLE_SECRET", secret)
	t.Setenv("PARENT_CONSOLE_CLIENT_ID", "service")
	t.Setenv("PARENT_CONSOLE_CLIENT_SECRET", "synthetic")
	c := NewParentAccessClient()
	c.httpClient.Transport = parentTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "https://console.xinbao-ai.com/internal/parent/channels", r.URL.String())
		require.Equal(t, "service", r.Header.Get("CF-Access-Client-Id"))
		require.Equal(t, "synthetic", r.Header.Get("CF-Access-Client-Secret"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"actor_id":1,"search":"sample","offset":0,"limit":50}`, string(body))
		sign := strings.Join([]string{"console-v1", r.Header.Get("X-Parent-Timestamp"), r.Header.Get("X-Parent-Nonce"), "POST", "/internal/parent/channels", "https://console.xinbao-ai.com", hex.EncodeToString(common.Sha256Raw(body))}, "\n")
		assert.Equal(t, common.HmacSha256(sign, secret), r.Header.Get("X-Parent-Signature"))
		return parentServiceResponse(`{"success":true,"data":{"items":[{"channel_id":"A","name":"sample","enabled":true,"version":10}],"total":1}}`)
	})
	channels, err := c.Channels(context.Background(), 1, "sample", 0, 50)
	require.NoError(t, err)
	require.Len(t, channels.Items, 1)
	assert.Equal(t, 10, channels.Items[0].Version)
}

func TestParentBindingDistinguishesRecordedConflictFromTransportFailure(t *testing.T) {
	client := NewParentAccessClient()
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{409, `{"error":"channel_conflict"}`, model.ErrParentChanged},
		{409, `{"error":"nonce_replay"}`, ErrParentSync},
		{503, `{"error":"channel_conflict"}`, ErrParentSync},
		{409, `<html>failed</html>`, ErrParentSync},
	} {
		client.httpClient.Transport = parentTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		req, err := http.NewRequest(http.MethodPost, parentConsoleHost+"/internal/parent/binding", nil)
		require.NoError(t, err)
		assert.ErrorIs(t, client.request(req, &struct{}{}), tc.want)
	}
}
