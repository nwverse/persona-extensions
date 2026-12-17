package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// tickstep relay endpoints used by the upstream aliyunpan login flow.
// See github.com/tickstep/aliyunpan internal/functions/panlogin/login_helper.go.
const tickstepBase = "https://api.tickstep.com"

type qrCreateResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		TokenURL    string `json:"tokenUrl"`
		ExpiredTime int    `json:"expiredTime"`
	} `json:"data"`
}

type qrStatusResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data *struct {
		QRCodeStatus string `json:"qrCodeStatus"`
	} `json:"data"`
}

type qrImageResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data string `json:"data"` // data:image/png;base64,...
}

// qrStatusClient is the HTTP surface login polling needs. Indirected for tests.
type qrStatusClient interface {
	Create(ctx context.Context, key string) (tokenID string, expiresIn int, err error)
	Status(ctx context.Context, tokenID string) (string, error)
	ImageDataURI(ctx context.Context, tokenID string) (string, error)
}

type tickstepClient struct {
	baseURL string
	http    *http.Client
}

func newTickstepClient() *tickstepClient {
	return &tickstepClient{baseURL: tickstepBase, http: &http.Client{Timeout: 20 * time.Second}}
}

func (c *tickstepClient) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aliyunpan/persona-alipan")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("relay HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode relay response: %w", err)
	}
	return nil
}

func (c *tickstepClient) Create(ctx context.Context, key string) (string, int, error) {
	path := "/auth/tickstep/aliyunpan/token/qrcode/create?ip=127.0.0.1&os=" + runtime.GOOS + "&arch=" + runtime.GOARCH + "&version=v0.4.0&key=" + key
	var r qrCreateResp
	if err := c.getJSON(ctx, path, &r); err != nil {
		return "", 0, err
	}
	if r.Code != 0 {
		return "", 0, fmt.Errorf("qr create failed: %s", r.Msg)
	}
	tokenID := extractTokenID(r.Data.TokenURL)
	if tokenID == "" {
		return "", 0, fmt.Errorf("qr create returned no tokenId")
	}
	return tokenID, r.Data.ExpiredTime, nil
}

func (c *tickstepClient) Status(ctx context.Context, tokenID string) (string, error) {
	path := "/auth/tickstep/aliyunpan/token/qrcode/status?tokenId=" + tokenID
	var r qrStatusResp
	if err := c.getJSON(ctx, path, &r); err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("qr status failed: %s", r.Msg)
	}
	if r.Data == nil {
		// The relay returns data:null right after creation in some versions;
		// treat as NEW (waiting for scan).
		return "NEW", nil
	}
	return strings.ToUpper(r.Data.QRCodeStatus), nil
}

func (c *tickstepClient) ImageDataURI(ctx context.Context, tokenID string) (string, error) {
	path := "/auth/tickstep/aliyunpan/token/qrcode/image?tokenId=" + tokenID
	var r qrImageResp
	if err := c.getJSON(ctx, path, &r); err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("qr image failed: %s", r.Msg)
	}
	return r.Data, nil
}

// extractTokenID pulls tokenId from the tokenUrl query string.
func extractTokenID(tokenURL string) string {
	i := strings.Index(tokenURL, "tokenId=")
	if i < 0 {
		return ""
	}
	v := tokenURL[i+len("tokenId="):]
	if j := strings.IndexAny(v, "&?#"); j >= 0 {
		v = v[:j]
	}
	return v
}
