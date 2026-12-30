package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// links are the API's own URLs to upload to. Each carries its company, when it
// expires, and a signature of both and of the upload it is for, so that whoever
// holds one may send that file and nothing else.
type links struct {
	secret []byte
	site   string
}

func (l links) to(tenantID, upload uuid.UUID, until time.Time) string {
	expires := strconv.FormatInt(until.Unix(), 10)
	token := tenantID.String() + "." + expires + "." + l.sign(tenantID.String(), upload, expires)
	return l.site + "/api/v1/driver/uploads/" + upload.String() + "?" + url.Values{"token": {token}}.Encode()
}

func (l links) sign(tenantID string, upload uuid.UUID, expires string) string {
	mac := hmac.New(sha256.New, l.secret)
	mac.Write([]byte("upload\x00" + tenantID + "\x00" + upload.String() + "\x00" + expires))
	return hex.EncodeToString(mac.Sum(nil))
}

// company is whose upload a token lets someone send; false for one that isn't ours,
// is for another upload, or has expired.
func (l links) company(token string, upload uuid.UUID, now time.Time) (uuid.UUID, bool) {
	tenant, rest, _ := strings.Cut(token, ".")
	expires, signature, _ := strings.Cut(rest, ".")
	until, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || now.Unix() > until {
		return uuid.Nil, false
	}
	if !hmac.Equal([]byte(signature), []byte(l.sign(tenant, upload, expires))) {
		return uuid.Nil, false
	}
	tenantID, err := uuid.Parse(tenant)
	return tenantID, err == nil
}
