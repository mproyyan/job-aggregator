package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mproyyan/job-aggregator/internal/connector"
)

const (
	defaultCallTimeout = 75 * time.Second
	maxPendingPolls    = 12
)

// HealInfo describes an automatic self-heal performed by api-anything.
type HealInfo struct {
	Strategy string   `json:"strategy"`
	Changes  []string `json:"changes"`
}

// NextRequest describes a follow-up request returned by api-anything serve.
type NextRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// CallResponse models the JSON payload returned by api-anything serve /v1/call and /v1/jobs.
type CallResponse struct {
	Ok           bool            `json:"ok"`
	Class        string          `json:"class"`
	Data         json.RawMessage `json:"data"`
	Job          string          `json:"job"`
	NextRequest  *NextRequest    `json:"nextRequest"`
	NextPage     json.RawMessage `json:"nextPage"`
	HasMore      *bool           `json:"hasMore"`
	Tier         int             `json:"tier"`
	Healed       bool            `json:"healed"`
	Heal         *HealInfo       `json:"heal"`
	Ms           int             `json:"ms"`
	Reason       string          `json:"reason"`
	Retry        string          `json:"retry"`
	RetryAfterMs int64           `json:"retryAfterMs"`
	Cooling      bool            `json:"cooling"`
	Budget       bool            `json:"budget"`
}

// NextPageString returns NextPage as a trimmed string (handling both JSON strings and numbers).
func (r *CallResponse) NextPageString() string {
	raw := bytes.TrimSpace(r.NextPage)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return strconv.FormatInt(n, 10)
	}
	return strings.Trim(string(raw), `"`)
}

// HealthResponse models GET /v1/health.
type HealthResponse struct {
	Ok      bool   `json:"ok"`
	Version string `json:"version"`
}

// Client communicates with an internal api-anything serve sidecar container.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// ClientOption configures a Sidecar Client.
type ClientOption func(*Client)

// WithHTTPClient overrides the default HTTP client.
func WithHTTPClient(c *http.Client) ClientOption {
	return func(cl *Client) {
		if c != nil {
			cl.httpClient = c
		}
	}
}

// NewClient creates an HTTP client for api-anything serve.
func NewClient(baseURL, token string, opts ...ClientOption) *Client {
	cl := &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		httpClient: &http.Client{
			Timeout: defaultCallTimeout,
		},
	}
	for _, opt := range opts {
		opt(cl)
	}
	return cl
}

// Health checks GET /v1/health on the sidecar.
func (c *Client) Health(ctx context.Context) (HealthResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/health", nil)
	if err != nil {
		return HealthResponse{}, fmt.Errorf("build sidecar health request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return HealthResponse{}, fmt.Errorf("sidecar health request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return HealthResponse{}, fmt.Errorf("read sidecar health response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return HealthResponse{}, fmt.Errorf("sidecar health status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var hr HealthResponse
	if err := json.Unmarshal(body, &hr); err != nil {
		return HealthResponse{}, fmt.Errorf("decode sidecar health response: %w", err)
	}
	return hr, nil
}

// Call invokes POST /v1/call/{site}/{op}, polling GET /v1/jobs/{id} if class == "pending".
func (c *Client) Call(ctx context.Context, site, op string, args map[string]any) (*CallResponse, error) {
	if args == nil {
		args = map[string]any{}
	}
	payload, err := json.Marshal(map[string]any{
		"args": args,
		"view": map[string]any{
			"maxChars": 200000,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("marshal sidecar call args: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1/call/%s/%s", c.baseURL, site, op)
	res, err := c.doJSON(ctx, http.MethodPost, endpoint, payload, site)
	if err != nil {
		return nil, err
	}

	for poll := 0; !res.Ok && res.Class == "pending" && res.Job != ""; poll++ {
		if poll >= maxPendingPolls {
			return nil, fmt.Errorf("%s/%s sidecar job %s exceeded max pending polls (%d)", site, op, res.Job, maxPendingPolls)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		pollPath := fmt.Sprintf("/v1/jobs/%s", res.Job)
		if res.NextRequest != nil && res.NextRequest.Path != "" {
			pollPath = res.NextRequest.Path
		}
		res, err = c.doJSON(ctx, http.MethodGet, c.baseURL+pollPath, nil, site)
		if err != nil {
			return nil, err
		}
	}

	if !res.Ok {
		return res, mapCallFailure(site, res)
	}
	return res, nil
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, bodyBytes []byte, site string) (*CallResponse, error) {
	var bodyReader io.Reader
	if bodyBytes != nil {
		bodyReader = bytes.NewReader(bodyBytes)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build sidecar %s request: %w", method, err)
	}
	if bodyBytes != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute sidecar %s %s: %w", method, endpoint, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("read sidecar response: %w", err)
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		var parsed CallResponse
		_ = json.Unmarshal(respBytes, &parsed)
		retryAfter := connector.ParseRetryAfter(resp.Header.Get("Retry-After"), 5*time.Second)
		if parsed.RetryAfterMs > 0 {
			retryAfter = time.Duration(parsed.RetryAfterMs) * time.Millisecond
		}
		return nil, &connector.RateLimitError{
			Portal:     site,
			RetryAfter: retryAfter,
			Reason:     nonEmpty(parsed.Reason, "sidecar busy (http 429)"),
		}
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &connector.BlockedError{
			Portal: site,
			Reason: fmt.Sprintf("sidecar rejected request with http %d", resp.StatusCode),
		}
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sidecar %s %s returned http %d: %s", method, endpoint, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed CallResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("decode sidecar response: %w", err)
	}
	return &parsed, nil
}

func mapCallFailure(site string, res *CallResponse) error {
	switch res.Class {
	case "rate":
		retryAfter := 2 * time.Minute
		if res.RetryAfterMs > 0 {
			retryAfter = time.Duration(res.RetryAfterMs) * time.Millisecond
		}
		return &connector.RateLimitError{
			Portal:     site,
			RetryAfter: retryAfter,
			Reason:     nonEmpty(res.Reason, "rate limited"),
		}
	case "blocked", "auth":
		return &connector.BlockedError{
			Portal: site,
			Reason: nonEmpty(res.Reason, res.Class),
		}
	case "drift":
		return &connector.DriftError{
			Portal: site,
			Reason: nonEmpty(res.Reason, "schema drift"),
		}
	default:
		return fmt.Errorf("%s sidecar call failed (class=%s): %s", site, res.Class, res.Reason)
	}
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}
