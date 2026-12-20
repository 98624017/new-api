package service

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	parentServiceTimeout    = 8 * time.Second
	parentServiceReplyLimit = 2 << 20
	parentCloudflareAPI     = "https://api.cloudflare.com/client/v4/accounts/"
	parentConsoleHost       = "https://console.xinbao-ai.com"
)

var (
	ErrParentSync      = errors.New("授权同步未完成，请核对服务配置后重试")
	parentCFIdentifier = regexp.MustCompile(`^[a-zA-Z0-9-]{8,64}$`)
)

type ParentAccessClient struct {
	httpClient *http.Client
}

func NewParentAccessClient() *ParentAccessClient {
	return &ParentAccessClient{httpClient: &http.Client{
		Timeout:       parentServiceTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *ParentAccessClient) request(req *http.Request, target any) error {
	res, err := s.httpClient.Do(req)
	if err != nil {
		return ErrParentSync
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict && req.URL.Path == "/internal/parent/binding" {
		var failure struct {
			Error string `json:"error"`
		}
		if common.DecodeJson(io.LimitReader(res.Body, parentServiceReplyLimit), &failure) == nil && failure.Error == "channel_conflict" {
			return model.ErrParentChanged
		}
	}
	if res.StatusCode != http.StatusOK {
		return ErrParentSync
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, parentServiceReplyLimit+1))
	if err != nil || len(body) > parentServiceReplyLimit || common.Unmarshal(body, target) != nil {
		return ErrParentSync
	}
	return nil
}

type parentGroup struct {
	ID      string                         `json:"id,omitempty"`
	Name    string                         `json:"name"`
	Include []map[string]map[string]string `json:"include"`
	Exclude []any                          `json:"exclude"`
	Require []any                          `json:"require"`
	Default bool                           `json:"is_default,omitempty"`
}

func (s *ParentAccessClient) replaceEmails(ctx context.Context, emails []string) error {
	account, group := os.Getenv("PARENT_CF_ACCOUNT_ID"), os.Getenv("PARENT_CF_GROUP_ID")
	name, token := os.Getenv("PARENT_CF_GROUP_NAME"), os.Getenv("PARENT_CF_ACCESS_TOKEN")
	if name == "" || token == "" || !parentCFIdentifier.MatchString(account) || !parentCFIdentifier.MatchString(group) {
		return ErrParentSync
	}
	endpoint := parentCloudflareAPI + account + "/access/groups/" + group
	groupRequest := func(method string, body []byte) ([]string, error) {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, ErrParentSync
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		var response struct {
			Success bool        `json:"success"`
			Result  parentGroup `json:"result"`
		}
		if err = s.request(req, &response); err != nil || !response.Success {
			return nil, ErrParentSync
		}
		g := response.Result
		if g.ID != group || g.Name != name || g.Default || len(g.Require) != 0 || len(g.Exclude) != 0 || g.Include == nil {
			return nil, ErrParentSync
		}
		actual := make([]string, 0, len(g.Include))
		for _, rule := range g.Include {
			if len(rule) != 1 || len(rule["email"]) != 1 || rule["email"]["email"] == "" {
				return nil, ErrParentSync
			}
			actual = append(actual, rule["email"]["email"])
		}
		slices.Sort(actual)
		return actual, nil
	}
	want := slices.Clone(emails)
	// Cloudflare 拒绝空 Include（12130）。此不可投递地址同时由管理应用策略排除。
	if len(want) == 0 {
		want = []string{"no-agents@xinbao.invalid"}
	}
	slices.Sort(want)
	current, err := groupRequest(http.MethodGet, nil)
	if err != nil {
		return err
	}
	if slices.Equal(want, current) {
		return nil
	}
	g := parentGroup{Name: name, Include: []map[string]map[string]string{}, Require: []any{}, Exclude: []any{}}
	for _, address := range want {
		g.Include = append(g.Include, map[string]map[string]string{"email": {"email": address}})
	}
	body, err := common.Marshal(g)
	if err != nil {
		return err
	}
	if _, err = groupRequest(http.MethodPut, body); err != nil {
		return err
	}
	current, err = groupRequest(http.MethodGet, nil)
	if err != nil || !slices.Equal(want, current) {
		return ErrParentSync
	}
	return nil
}

func (s *ParentAccessClient) console(ctx context.Context, action string, payload, target any) error {
	origin, secret := os.Getenv("PARENT_CONSOLE_ORIGIN"), os.Getenv("PARENT_CONSOLE_SECRET")
	id, key := os.Getenv("PARENT_CONSOLE_CLIENT_ID"), os.Getenv("PARENT_CONSOLE_CLIENT_SECRET")
	if origin != parentConsoleHost || len(secret) < 32 || id == "" || key == "" {
		return ErrParentSync
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	path := "/internal/parent/" + action
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(data))
	if err != nil {
		return ErrParentSync
	}
	timestamp, nonce := strconv.FormatInt(time.Now().Unix(), 10), common.GetUUID()
	signing := strings.Join([]string{"console-v1", timestamp, nonce, http.MethodPost, path, origin, hex.EncodeToString(common.Sha256Raw(data))}, "\n")
	req.Header.Set("CF-Access-Client-Id", id)
	req.Header.Set("CF-Access-Client-Secret", key)
	req.Header.Set("X-Parent-Timestamp", timestamp)
	req.Header.Set("X-Parent-Nonce", nonce)
	req.Header.Set("X-Parent-Signature", common.HmacSha256(signing, secret))
	req.Header.Set("Content-Type", "application/json")
	envelope := struct {
		Success bool `json:"success"`
		Data    any  `json:"data"`
	}{Data: target}
	if err = s.request(req, &envelope); err != nil {
		return err
	}
	if !envelope.Success || envelope.Data == nil {
		return ErrParentSync
	}
	return nil
}

func (s *ParentAccessClient) Sync(ctx context.Context, a *model.ParentAccount) error {
	var authorityErr, directoryErr error
	if a.Version != a.BrandVersion {
		payload := map[string]any{
			"actor_id": a.AuthorityActorID, "parent_id": a.ID, "enabled": !a.Frozen, "version": a.Version,
			"request_id": "authority_" + strconv.Itoa(a.ID) + "_" + strconv.Itoa(a.Version),
		}
		var response struct {
			Version int `json:"version"`
		}
		authorityErr = s.console(ctx, "authority", payload, &response)
		if authorityErr == nil {
			if response.Version != a.Version {
				authorityErr = ErrParentSync
			} else {
				authorityErr = model.ConfirmParentAuthority(a)
			}
		}
	}
	if a.Version != a.EmailVersion {
		directoryErr = model.SyncParentDirectory(func(emails []string) error { return s.replaceEmails(ctx, emails) })
	}
	return errors.Join(authorityErr, directoryErr)
}

type ParentChannel struct {
	ChannelID string `json:"channel_id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	ParentID  int    `json:"parent_id"`
	Version   int    `json:"version"`
}

type ParentChannels struct {
	Items []ParentChannel `json:"items"`
	Total int             `json:"total"`
}

func (s *ParentAccessClient) Channels(ctx context.Context, actorID int, search string, offset, limit int) (*ParentChannels, error) {
	var result ParentChannels
	err := s.console(ctx, "channels", map[string]any{"actor_id": actorID, "search": search, "offset": offset, "limit": limit}, &result)
	if err != nil || result.Items == nil || result.Total < 0 || len(result.Items) > limit {
		return nil, ErrParentSync
	}
	for _, item := range result.Items {
		if item.ChannelID == "" || item.Name == "" || item.ParentID < 0 || item.Version < 0 {
			return nil, ErrParentSync
		}
	}
	return &result, nil
}

func (s *ParentAccessClient) Bind(ctx context.Context, req model.ParentBindingRequest) (int, error) {
	stored, err := model.BeginParentBinding(req)
	if err != nil {
		return 0, err
	}
	if stored.Version > 0 {
		return stored.Version, nil
	}
	var response struct {
		Version int `json:"version"`
	}
	payload := map[string]any{"actor_id": req.ActorID, "request_id": req.RequestID, "channel_id": req.ChannelID,
		"parent_id": req.ParentID, "expected_version": req.ExpectedVersion}
	if err := s.console(ctx, "binding", payload, &response); err != nil {
		if errors.Is(err, model.ErrParentChanged) {
			if persist := model.RejectParentBinding(*stored); persist != nil {
				return 0, persist
			}
		}
		return 0, err
	}
	if err := model.FinishParentBinding(*stored, response.Version); err != nil {
		return 0, err
	}
	return response.Version, nil
}
