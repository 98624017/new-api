package middleware

import (
	"bytes"
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const parentBodyLimit = 1 << 20

var (
	parentSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
	parentNonce  = regexp.MustCompile(`^[0-9a-fA-F-]{32,36}$`)
)

func verifyParentForward(c *gin.Context) (model.ParentIdentity, error) {
	secret := os.Getenv("PARENT_SERVICE_SECRET")
	id := model.ParentIdentity{Origin: c.GetHeader("X-Parent-Origin"), Audience: c.GetHeader("X-Parent-Audience"),
		Email: c.GetHeader("X-Parent-Email"), ServiceID: os.Getenv("PARENT_SERVICE_ID"),
		Session: c.GetHeader("X-Parent-Session"), CSRF: c.GetHeader("X-Parent-CSRF")}
	identity := c.GetHeader("X-Parent-Identity")
	nonce := c.GetHeader("X-Parent-Nonce")
	verifiedAt, timestamp := c.GetHeader("X-Parent-Verified-At"), c.GetHeader("X-Parent-Timestamp")
	if len(secret) < 32 || id.ServiceID == "" || id.Email == "" || len(id.Email) > 254 || id.Email != model.NormalizeEmail(id.Email) ||
		id.Origin == "" || id.Origin != model.ParentManageOrigin() || id.Audience == "" || !parentSHA256.MatchString(identity) ||
		!parentNonce.MatchString(nonce) || (id.Session != "" && len(id.Session) != 48) || (id.CSRF != "" && !parentSHA256.MatchString(id.CSRF)) {
		return id, model.ErrParentAccessDenied
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	now, skew := time.Now().Unix(), int64(model.ParentServiceSkew/time.Second)
	if err != nil || ts <= now-skew || ts > now+skew {
		return id, model.ErrParentAccessDenied
	}
	id.VerifiedAt, err = strconv.ParseInt(verifiedAt, 10, 64)
	if err != nil {
		return id, model.ErrParentAccessDenied
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, parentBodyLimit))
	if err != nil {
		return id, model.ErrParentAccessDenied
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	signing := strings.Join([]string{"parent-v1", timestamp, nonce, c.Request.Method, c.Request.URL.RequestURI(), id.Origin, id.Audience,
		id.Email, verifiedAt, identity, id.Session, id.CSRF, hex.EncodeToString(common.Sha256Raw(body))}, "\n")
	if !hmac.Equal([]byte(common.HmacSha256(signing, secret)), []byte(c.GetHeader("X-Parent-Signature"))) {
		return id, model.ErrParentAccessDenied
	}
	return id, model.ConsumeParentNonce(model.DB, "parent-api", nonce, ts+skew)
}

func rejectParent(c *gin.Context, err error) {
	status, msg := http.StatusUnauthorized, model.ErrParentAccessDenied.Error()
	if errors.Is(err, model.ErrParentRateLimited) {
		status, msg = http.StatusTooManyRequests, model.ErrParentRateLimited.Error()
	} else if !errors.Is(err, model.ErrParentAccessDenied) {
		status, msg = http.StatusServiceUnavailable, "管理服务暂不可用"
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "message": msg})
}

func ParentAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		id, err := verifyParentForward(c)
		if err != nil {
			rejectParent(c, err)
			return
		}
		open := c.FullPath() == "/api/parent/session" && c.Request.Method == http.MethodGet
		p, a, session, err := model.OpenParentSession(id, open, c.Request.Method != http.MethodGet)
		if err != nil {
			if auditErr := model.RecordParentAudit(model.DB, 0, 0, "parent.session", c.FullPath(), "denied"); auditErr != nil {
				err = auditErr
			}
			rejectParent(c, err)
			return
		}
		if open {
			c.Header("X-Parent-Session", session)
		}
		id.Session = session
		c.Set("parent", p)
		c.Set("parent_account", a)
		c.Set("parent_csrf", id.CSRFToken())
		c.Next()
	}
}
