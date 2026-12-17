package controller

import (
	"bytes"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const channelKeyTestSeed = "JBSWY3DPEHPK3PXP"

type channelKeyTestResponse struct {
	status  int
	Success bool
	Code    string
	Data    struct {
		Key      string
		Proof    string
		Verified bool
	}
}

type channelKeyTestBrowser struct {
	t       *testing.T
	router  *gin.Engine
	userID  int
	cookies *cookiejar.Jar
	token   string
}

func newChannelKeyTestBrowser(t *testing.T, router *gin.Engine, userID int) *channelKeyTestBrowser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &channelKeyTestBrowser{t: t, router: router, userID: userID, cookies: jar}
}

func (b *channelKeyTestBrowser) post(path string, payload gin.H, proof string) channelKeyTestResponse {
	b.t.Helper()
	body, err := common.Marshal(payload)
	require.NoError(b.t, err)
	req := httptest.NewRequest(http.MethodPost, "https://new-api.test"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("New-Api-User", strconv.Itoa(b.userID))
	req.Header.Set("X-Security-Proof", proof)
	req.Header.Set("Authorization", b.token)
	for _, cookie := range b.cookies.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	out := httptest.NewRecorder()
	b.router.ServeHTTP(out, req)
	b.cookies.SetCookies(req.URL, out.Result().Cookies())
	resp := channelKeyTestResponse{status: out.Code}
	require.NoError(b.t, common.Unmarshal(out.Body.Bytes(), &resp))
	return resp
}

func (b *channelKeyTestBrowser) verify(code string, channelID int) channelKeyTestResponse {
	b.t.Helper()
	return b.post("/verify", gin.H{"method": "2fa", "code": code, "channel_id": channelID}, "")
}

func channelKeyTwoFactorFixture(t *testing.T) (*gin.Engine, *model.User) {
	t.Helper()
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.TwoFABackupCode{},
		&model.PasskeyCredential{}, &model.ChannelKeyProof{}, &model.Channel{}, &model.Log{}))
	root := &model.User{Username: "channel-key-fixture", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	root.SetAccessToken("synthetic-management-token")
	require.NoError(t, db.Create(root).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: root.Id, Secret: channelKeyTestSeed, IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.PasskeyCredential{UserID: root.Id, CredentialID: "dGVzdA==", PublicKey: "dGVzdA=="}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 41, Name: "fixture", Key: "fixture-secret-one"}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 42, Name: "second", Key: "fixture-secret-two"}).Error)

	router := gin.New()
	router.Use(sessions.Sessions("session", cookie.NewStore([]byte("local-fixture-signing-key"))))
	router.POST("/login", func(c *gin.Context) { setupLogin(root, c) })
	router.POST("/old-login", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("id", root.Id)
		s.Set("username", root.Username)
		s.Set("role", root.Role)
		s.Set("status", root.Status)
		s.Set(SecureVerificationSessionKey, time.Now().Unix())
		s.Set(secureVerificationMethodSessionKey, secureVerificationMethod2FA)
		s.Set(PasskeyReadySessionKey, time.Now().Unix())
		require.NoError(t, s.Save())
		common.ApiSuccess(c, nil)
	})
	router.POST("/verify", middleware.UserAuth(), UniversalVerify)
	router.POST("/channel/:id/key", middleware.UserAuth(), GetChannelKey)
	return router, root
}

func TestChannelKeyTwoFactorProofScope(t *testing.T) {
	router, root := channelKeyTwoFactorFixture(t)
	browser := newChannelKeyTestBrowser(t, router, root.Id)
	require.True(t, browser.post("/old-login", nil, "").Success)
	require.Equal(t, "VERIFICATION_REQUIRED", browser.post("/channel/41/key", nil, "").Code)
	assert.False(t, browser.post("/verify", gin.H{"method": "passkey", "channel_id": 41}, "").Success)
	profile := browser.post("/verify", gin.H{"method": "passkey"}, "")
	require.True(t, profile.Data.Verified)
	assert.Empty(t, profile.Data.Proof)
	assert.Equal(t, "VERIFICATION_REQUIRED", browser.post("/channel/41/key", nil, "").Code)

	code, err := totp.GenerateCode(channelKeyTestSeed, time.Now())
	require.NoError(t, err)
	for _, invalidID := range []any{nil, 0, -5, 1.5, "41"} {
		resp := browser.post("/verify", gin.H{"method": "2fa", "channel_id": invalidID, "code": code}, "")
		assert.False(t, resp.Success)
		assert.Empty(t, resp.Data.Proof)
	}
	proof := browser.verify(code, 41).Data.Proof
	require.NotEmpty(t, proof)
	assert.Equal(t, "VERIFICATION_INVALID", browser.verify(code[:3]+" "+code[3:], 42).Code)

	secondLogin := newChannelKeyTestBrowser(t, router, root.Id)
	require.True(t, secondLogin.post("/login", nil, "").Success)
	assert.Equal(t, "VERIFICATION_INVALID", secondLogin.verify(code, 42).Code)
	assert.Equal(t, "VERIFICATION_INVALID", secondLogin.post("/channel/41/key", nil, proof).Code)
	assert.Equal(t, "VERIFICATION_INVALID", browser.post("/channel/42/key", nil, proof).Code)
	read := browser.post("/channel/41/key", nil, proof)
	require.True(t, read.Success)
	assert.Equal(t, "fixture-secret-one", read.Data.Key)
	assert.Equal(t, "VERIFICATION_INVALID", browser.post("/channel/41/key", nil, proof).Code)

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeManage).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	for i, action := range []string{"channel.key_verification", "channel.key_view"} {
		var entry struct {
			Op struct {
				Action string
				Params map[string]any
			}
			AdminInfo struct {
				AuthMethod string `json:"auth_method"`
			} `json:"admin_info"`
		}
		require.NoError(t, common.UnmarshalJsonStr(logs[i].Other, &entry))
		assert.Equal(t, root.Id, logs[i].UserId)
		assert.Equal(t, "session", entry.AdminInfo.AuthMethod)
		assert.Equal(t, action, entry.Op.Action)
		assert.Equal(t, float64(41), entry.Op.Params["id"])
		if i == 0 {
			assert.Equal(t, map[string]any{"id": float64(41), "method": "2fa"}, entry.Op.Params)
		}
		for _, sensitive := range []string{code, proof, channelKeyTestSeed, read.Data.Key} {
			assert.NotContains(t, logs[i].Content+logs[i].Other, sensitive)
		}
	}
}

func TestChannelKeyBackupCodeRequiresCurrentRootLogin(t *testing.T) {
	router, root := channelKeyTwoFactorFixture(t)
	const backup = "ABCD-1234"
	require.NoError(t, model.CreateBackupCodes(root.Id, []string{backup, "WXYZ-4321"}))
	browser := newChannelKeyTestBrowser(t, router, root.Id)
	browser.token = root.GetAccessToken()
	assert.Equal(t, http.StatusUnauthorized, browser.verify(backup, 41).status)
	assert.Equal(t, http.StatusUnauthorized, browser.post("/channel/41/key", nil, "test").status)
	browser.token = ""

	require.True(t, browser.post("/old-login", nil, "").Success)
	require.True(t, browser.post("/login", nil, "").Success)
	assert.False(t, browser.post("/verify", gin.H{"method": "passkey"}, "").Success)
	browser.userID++
	assert.Equal(t, http.StatusUnauthorized, browser.verify(backup, 41).status)
	browser.userID = root.Id
	proof := browser.verify(strings.ToLower(strings.ReplaceAll(backup, "-", "")), 41).Data.Proof
	require.NotEmpty(t, proof)
	assert.False(t, browser.verify(backup, 42).Success)

	require.True(t, browser.post("/login", nil, "").Success)
	assert.Equal(t, "VERIFICATION_INVALID", browser.post("/channel/41/key", nil, proof).Code)
	next := browser.verify("WXYZ-4321", 41).Data.Proof
	require.NotEmpty(t, next)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", root.Id).Update("role", common.RoleAdminUser).Error)
	assert.Equal(t, http.StatusForbidden, browser.verify(backup, 42).status)
	read := browser.post("/channel/41/key", nil, next)
	assert.Equal(t, http.StatusForbidden, read.status)
	assert.Empty(t, read.Data.Key)
}

func TestChannelKeyBackupCodeSurvivesSessionSaveFailure(t *testing.T) {
	router, root := channelKeyTwoFactorFixture(t)
	router.POST("/unwritable-session/verify", middleware.UserAuth(), func(c *gin.Context) {
		sessions.Default(c).Set("unencodable-test-value", func() {})
		UniversalVerify(c)
	})
	const backup = "ABCD-1234"
	require.NoError(t, model.CreateBackupCodes(root.Id, []string{backup}))
	browser := newChannelKeyTestBrowser(t, router, root.Id)
	require.True(t, browser.post("/old-login", nil, "").Success)
	rejected := browser.post("/unwritable-session/verify", gin.H{"method": "2fa", "code": backup, "channel_id": 41}, "")
	require.Equal(t, http.StatusInternalServerError, rejected.status)
	assert.Empty(t, rejected.Data.Proof)
	proof := browser.verify(backup, 41).Data.Proof
	require.NotEmpty(t, proof)
	assert.True(t, browser.post("/channel/41/key", nil, proof).Success)
}
