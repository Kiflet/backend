package payments

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// telebirrRequest is a call to the payment gateway.
type telebirrRequest struct {
	Timestamp  string            `json:"timestamp"`
	NonceStr   string            `json:"nonce_str"`
	Method     string            `json:"method"`
	Version    string            `json:"version"`
	BizContent map[string]string `json:"biz_content"`
	Sign       string            `json:"sign"`
	SignType   string            `json:"sign_type"`
}

// telebirrResponse answers one. The gateway itself refuses with ErrorCode.
type telebirrResponse struct {
	Result     string          `json:"result"`
	Code       text            `json:"code"`
	Msg        string          `json:"msg"`
	BizContent map[string]text `json:"biz_content"`
	ErrorCode  text            `json:"errorCode"`
	ErrorMsg   string          `json:"errorMsg"`
}

// call signs and sends a request, getting a new token once if telebirr
// says the current one is no longer valid.
func (t *Telebirr) call(ctx context.Context, path, method string, biz map[string]string) (map[string]text, error) {
	for attempt := 0; ; attempt++ {
		token, err := t.apiToken(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		req := telebirrRequest{
			Timestamp: strconv.FormatInt(t.cfg.Now().Unix(), 10), NonceStr: nonce(),
			Method: method, Version: "1.0", BizContent: biz, SignType: signType,
		}
		fields := map[string]string{
			"timestamp": req.Timestamp, "nonce_str": req.NonceStr, "method": method, "version": req.Version,
		}
		maps.Copy(fields, biz)
		if req.Sign, err = signFields(t.key, fields); err != nil {
			return nil, err
		}
		var res telebirrResponse
		status, err := t.post(ctx, path, token, req, &res)
		if status == http.StatusUnauthorized && attempt == 0 {
			continue
		}
		if err != nil {
			return nil, err
		}
		if res.Result != "SUCCESS" || res.Code != "0" {
			return nil, fmt.Errorf("telebirr %s: %s %s", method,
				cmp.Or(res.Code, res.ErrorCode), cmp.Or(res.Msg, res.ErrorMsg))
		}
		return res.BizContent, nil
	}
}

// apiToken returns the API token, asking for a new one when it is about to
// expire or fresh is set.
func (t *Telebirr) apiToken(ctx context.Context, fresh bool) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !fresh && t.token != "" && t.cfg.Now().Before(t.tokenUntil) {
		return t.token, nil
	}
	var res struct {
		Token          string `json:"token"`
		ExpirationDate string `json:"expirationDate"`
	}
	secret := map[string]string{"appSecret": t.cfg.AppSecret}
	if _, err := t.post(ctx, "/payment/v1/token", "", secret, &res); err != nil {
		return "", err
	}
	if res.Token == "" {
		return "", errors.New("telebirr token: no token in the answer")
	}
	// The guide doesn't say which clock expirationDate is on, so a token is
	// kept for an hour at most; a 401 replaces it sooner.
	until := t.cfg.Now().Add(tokenLasts)
	if ends, err := time.Parse(compactTime, res.ExpirationDate); err == nil && ends.Add(-tokenMargin).Before(until) {
		until = ends.Add(-tokenMargin)
	}
	t.token, t.tokenUntil = res.Token, until
	return t.token, nil
}

// post sends body to the gateway, and reads its answer into out. The status is 0 when there
// was none.
func (t *Telebirr) post(ctx context.Context, path, token string, body, out any) (status int, err error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.cfg.APIURL+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-APP-Key", t.cfg.FabricAppID)
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, err := t.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("telebirr %s: %w", path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxTelebirrAnswer))
	if err != nil {
		return res.StatusCode, fmt.Errorf("telebirr %s: %w", path, err)
	}
	if res.StatusCode >= http.StatusMultipleChoices {
		return res.StatusCode, fmt.Errorf("telebirr %s: status %d: %s", path, res.StatusCode, excerpt(raw))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return res.StatusCode, fmt.Errorf("telebirr %s: %w", path, err)
	}
	return res.StatusCode, nil
}

// excerpt is the beginning of an answer, for an error.
func excerpt(b []byte) string {
	const most = 300
	s := strings.TrimSpace(string(b))
	if len(s) > most {
		s = s[:most] + "…"
	}
	return s
}
