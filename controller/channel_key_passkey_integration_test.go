package controller

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/stretchr/testify/require"
)

// A test authenticator signs the challenge returned by the real begin handler.
func signChannelReadAssertion(t *testing.T, privateKey ed25519.PrivateKey, credentialID []byte, rpID string, challenge string) []byte {
	t.Helper()
	clientData, err := common.Marshal(protocol.CollectedClientData{
		Type: protocol.AssertCeremony, Challenge: challenge, Origin: "https://" + rpID,
	})
	require.NoError(t, err)

	rpHash := sha256.Sum256([]byte(rpID))
	flags := protocol.FlagUserPresent | protocol.FlagUserVerified
	authData := append(rpHash[:], byte(flags))
	authData = binary.BigEndian.AppendUint32(authData, 1)
	clientHash := sha256.Sum256(clientData)
	signature := ed25519.Sign(privateKey, append(bytes.Clone(authData), clientHash[:]...))

	id := base64.RawURLEncoding.EncodeToString(credentialID)
	body, err := common.Marshal(gin.H{
		"id": id, "rawId": id, "type": "public-key",
		"response": protocol.AuthenticatorAssertionResponse{
			AuthenticatorResponse: protocol.AuthenticatorResponse{ClientDataJSON: clientData},
			AuthenticatorData:     authData, Signature: signature,
		},
	})
	require.NoError(t, err)
	return body
}

func TestChannelKeyPasskeyAuthorizesOneRead(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PasskeyCredential{}, &model.ChannelKeyProof{}, &model.Log{}))
	root := &model.User{Username: "channel-key-test", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(root).Error)
	channel := &model.Channel{Id: 42, Name: "fixture", Key: "fixture-channel-secret"}
	require.NoError(t, db.Create(channel).Error)

	const rpID = "new-api.test"
	const origin = "https://" + rpID
	settings := system_setting.GetPasskeySettings()
	previous := *settings
	t.Cleanup(func() { *settings = previous })
	*settings = system_setting.PasskeySettings{Enabled: true, RPDisplayName: "New API test", RPID: rpID, Origins: origin, UserVerification: "required"}

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	coseKey, err := webauthncbor.Marshal(map[int]any{
		1: webauthncose.OctetKey, 3: webauthncose.AlgEdDSA, -1: 6, -2: []byte(publicKey),
	})
	require.NoError(t, err)
	credentialID := []byte("registered-test-authenticator")
	require.NoError(t, db.Create(&model.PasskeyCredential{
		UserID: root.Id, CredentialID: base64.StdEncoding.EncodeToString(credentialID),
		PublicKey: base64.StdEncoding.EncodeToString(coseKey),
	}).Error)

	router := gin.New()
	router.Use(sessions.Sessions("session", cookie.NewStore([]byte("local-passkey-test-signing-key"))))
	router.POST("/login", func(c *gin.Context) { setupLogin(root, c) })
	router.POST("/begin", middleware.UserAuth(), PasskeyVerifyBegin)
	router.POST("/finish", middleware.UserAuth(), PasskeyVerifyFinish)
	router.POST("/channel/:id/key", middleware.RootAuth(), GetChannelKey)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	post := func(path string, payload []byte, proof string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, origin+path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("New-Api-User", strconv.Itoa(root.Id))
		if proof != "" {
			req.Header.Set("X-Security-Proof", proof)
		}
		for _, sessionCookie := range jar.Cookies(req.URL) {
			req.AddCookie(sessionCookie)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		jar.SetCookies(req.URL, out.Result().Cookies())
		return out
	}

	require.Equal(t, http.StatusOK, post("/login", nil, "").Code)
	begin := post("/begin?channel_id=42", nil, "")
	var started struct {
		Data struct{ Options protocol.CredentialAssertion }
	}
	require.NoError(t, common.Unmarshal(begin.Body.Bytes(), &started))
	challenge := started.Data.Options.Response.Challenge.String()
	require.NotEmpty(t, challenge)
	assertion := signChannelReadAssertion(t, privateKey, credentialID, rpID, challenge)
	finish := post("/finish?channel_id=42", assertion, "")
	var verified struct {
		Success bool
		Data    struct{ Proof string }
	}
	require.NoError(t, common.Unmarshal(finish.Body.Bytes(), &verified))
	require.True(t, verified.Success, finish.Body.String())
	require.NotEmpty(t, verified.Data.Proof)

	read := post("/channel/42/key", nil, verified.Data.Proof)
	var result struct {
		Success bool
		Data    struct{ Key string }
	}
	require.NoError(t, common.Unmarshal(read.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.Equal(t, channel.Key, result.Data.Key)
	repeated := post("/channel/42/key", nil, verified.Data.Proof)
	require.Equal(t, http.StatusForbidden, repeated.Code)
	require.NotContains(t, repeated.Body.String(), channel.Key)

	// A browser retry with the original ceremony cookie can never issue a second proof.
	jar.SetCookies(&url.URL{Scheme: "https", Host: rpID}, begin.Result().Cookies())
	repeatedFinish := post("/finish?channel_id=42", assertion, "")
	require.Equal(t, http.StatusForbidden, repeatedFinish.Code)
	require.NotContains(t, repeatedFinish.Body.String(), `"proof"`)
}
