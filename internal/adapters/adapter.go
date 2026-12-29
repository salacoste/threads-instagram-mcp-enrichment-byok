package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

const (
	// MaxUpstreamBodyBytes bounds all upstream adapter HTTP responses to 4 MiB.
	MaxUpstreamBodyBytes int64 = 4 << 20
	// DefaultUpstreamTimeout is the default outbound HTTP timeout for adapters.
	DefaultUpstreamTimeout = 20 * time.Second
	// UserAgent identifies outbound requests from this companion service.
	UserAgent = "threads-instagram-mcp-enrichment-byok/1.0"
)

// Adapter defines the pluggable upstream enrichment provider interface.
type Adapter interface {
	Name() string
	LookupProfile(ctx context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error)
	ListRecentPosts(ctx context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error)
	SearchTopic(ctx context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error)
}

// AdapterError represents a structured error with an HTTP status mapping.
type AdapterError struct {
	Status  int
	Code    string
	Message string
}

func (e *AdapterError) Error() string {
	return e.Message
}

// NewAdapterError creates a typed AdapterError.
func NewAdapterError(status int, code, message string) *AdapterError {
	return &AdapterError{
		Status:  status,
		Code:    code,
		Message: message,
	}
}

// NewFromEnv constructs the named adapter using process environment variables.
// Valid names: mock, modash, hypeauditor, apify, dwh.
func NewFromEnv(name string) (Adapter, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "mock":
		return NewMock(), nil
	case "modash":
		return NewModashFromEnv()
	case "hypeauditor":
		return NewHypeAuditorFromEnv()
	case "apify":
		return NewApifyFromEnv()
	case "dwh":
		return NewDWHFromEnv()
	default:
		return nil, fmt.Errorf("unknown adapter %q; supported: mock, modash, hypeauditor, apify, dwh", name)
	}
}

// SafeClientOption configures SafeHTTPClient.
type SafeClientOption func(*safeClientConfig)

type safeClientConfig struct {
	timeout           time.Duration
	maxBytes          int64
	allowPrivateIPs   bool
	allowInsecureTest bool
}

// WithTimeout overrides the default outbound request timeout.
func WithTimeout(d time.Duration) SafeClientOption {
	return func(c *safeClientConfig) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithMaxBytes overrides the maximum upstream response size (capped at MaxUpstreamBodyBytes).
func WithMaxBytes(n int64) SafeClientOption {
	return func(c *safeClientConfig) {
		if n > 0 && n <= MaxUpstreamBodyBytes {
			c.maxBytes = n
		}
	}
}

// WithAllowPrivateIPs permits dialing RFC1918/private VPC endpoints while still
// enforcing HTTPS and blocking redirects (intended for internal DWH gateways).
func WithAllowPrivateIPs(allow bool) SafeClientOption {
	return func(c *safeClientConfig) {
		c.allowPrivateIPs = allow
	}
}

// withAllowInsecureTestServer permits http:// and loopback connections strictly in unit tests.
func withAllowInsecureTestServer(allow bool) SafeClientOption {
	return func(c *safeClientConfig) {
		c.allowInsecureTest = allow
	}
}

// SafeHTTPClient wraps net/http with SSRF dial-time IP filtering, zero redirects,
// HTTPS enforcement, bounded response reading (<= 4 MiB), and secret redaction.
type SafeHTTPClient struct {
	client            *http.Client
	maxBytes          int64
	allowInsecureTest bool
}

// ErrRedirectBlocked is returned when an upstream responds with any 3xx redirect.
var ErrRedirectBlocked = errors.New("upstream HTTP redirects are forbidden")

// NewSafeHTTPClient creates an SSRF-hardened outbound HTTP client.
func NewSafeHTTPClient(opts ...SafeClientOption) *SafeHTTPClient {
	cfg := safeClientConfig{
		timeout:  DefaultUpstreamTimeout,
		maxBytes: MaxUpstreamBodyBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	tr := &http.Transport{
		Proxy:                 nil, // Never silently route through ambient HTTP_PROXY for SSRF safety.
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid dial address: %w", err)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("dns lookup failed for %q: %w", host, err)
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("no IP addresses resolved for %q", host)
			}
			var lastErr error
			for _, ipAddr := range ips {
				parsed, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok {
					continue
				}
				parsed = parsed.Unmap()
				if err := checkDialAddr(parsed, cfg.allowPrivateIPs, cfg.allowInsecureTest); err != nil {
					return nil, err
				}
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(parsed.String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("failed to connect to %q", host)
		},
	}

	return &SafeHTTPClient{
		client: &http.Client{
			Transport: tr,
			Timeout:   cfg.timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return ErrRedirectBlocked
			},
		},
		maxBytes:          cfg.maxBytes,
		allowInsecureTest: cfg.allowInsecureTest,
	}
}

func checkDialAddr(addr netip.Addr, allowPrivate, allowInsecureTest bool) error {
	if allowInsecureTest {
		return nil
	}
	if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return fmt.Errorf("blocked dial to non-public IP %s", addr)
	}
	// Block CGNAT 100.64.0.0/10 and cloud metadata 169.254.0.0/16 explicitly.
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	if cgnat.Contains(addr) {
		return fmt.Errorf("blocked dial to CGNAT IP %s", addr)
	}
	if !allowPrivate && addr.IsPrivate() {
		return fmt.Errorf("blocked dial to private IP %s", addr)
	}
	return nil
}

// ValidateBaseURL parses and validates an upstream base URL.
func (c *SafeHTTPClient) ValidateBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid upstream base URL")
	}
	if u.User != nil {
		return nil, fmt.Errorf("upstream base URL must not contain embedded credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("upstream base URL must not contain query parameters or fragments")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(c.allowInsecureTest && scheme == "http") {
		return nil, fmt.Errorf("upstream base URL must use https:// (got %q)", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

// Do executes an outbound HTTP request with bounded response reading and secret redaction.
func (c *SafeHTTPClient) Do(ctx context.Context, method, rawURL string, headers map[string]string, reqBody any, secrets ...string) (int, []byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return 0, nil, NewAdapterError(http.StatusBadGateway, "upstream_url_invalid", "invalid upstream request URL")
	}
	if u.User != nil {
		return 0, nil, NewAdapterError(http.StatusBadGateway, "upstream_url_invalid", "upstream URL must not contain credentials")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(c.allowInsecureTest && scheme == "http") {
		return 0, nil, NewAdapterError(http.StatusBadGateway, "upstream_scheme_blocked", "upstream URL must use https://")
	}

	var bodyReader io.Reader
	if reqBody != nil {
		encoded, merr := json.Marshal(reqBody)
		if merr != nil {
			return 0, nil, fmt.Errorf("marshal upstream request: %w", merr)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return 0, nil, NewAdapterError(http.StatusBadGateway, "upstream_request_error", RedactSecrets(err.Error(), secrets...))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		if errors.Is(err, ErrRedirectBlocked) {
			return 0, nil, NewAdapterError(http.StatusBadGateway, "upstream_redirect_blocked", "upstream HTTP redirects are forbidden")
		}
		return 0, nil, NewAdapterError(http.StatusBadGateway, "upstream_transport_error", fmt.Sprintf("upstream request failed: %s", RedactSecrets(err.Error(), secrets...)))
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := readBounded(resp.Body, c.maxBytes)
	if err != nil {
		return resp.StatusCode, nil, NewAdapterError(http.StatusBadGateway, "upstream_body_too_large", err.Error())
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(data))
		if len(snippet) > 256 {
			snippet = snippet[:256]
		}
		snippet = RedactSecrets(snippet, secrets...)
		status := http.StatusBadGateway
		code := "upstream_error"
		switch resp.StatusCode {
		case http.StatusNotFound:
			status = http.StatusNotFound
			code = "not_found"
		case http.StatusTooManyRequests:
			status = http.StatusTooManyRequests
			code = "upstream_rate_limited"
		case http.StatusNotImplemented:
			status = http.StatusNotImplemented
			code = "not_implemented"
		}
		return resp.StatusCode, data, NewAdapterError(status, code, fmt.Sprintf("upstream returned HTTP %d: %s", resp.StatusCode, snippet))
	}

	return resp.StatusCode, data, nil
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	lr := io.LimitReader(r, limit+1)
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, fmt.Errorf("read upstream response: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("upstream response exceeded maximum allowed size of %d bytes", limit)
	}
	return b, nil
}

// RedactSecrets replaces any non-empty secret (and its URL-escaped form) with [REDACTED].
func RedactSecrets(input string, secrets ...string) string {
	out := input
	for _, s := range secrets {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		out = strings.ReplaceAll(out, trimmed, "[REDACTED]")
		escaped := url.QueryEscape(trimmed)
		if escaped != trimmed {
			out = strings.ReplaceAll(out, escaped, "[REDACTED]")
		}
	}
	return out
}

// ParseOffsetCursor parses an "offset:<n>" cursor into a non-negative slice offset.
func ParseOffsetCursor(cursor string) int {
	c := strings.TrimSpace(cursor)
	if !strings.HasPrefix(c, "offset:") {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimPrefix(c, "offset:"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// PaginatePosts slices posts using an offset cursor and returns the page and next_cursor.
func PaginatePosts(posts []contract.EnrichedPost, limit int, cursor string) ([]contract.EnrichedPost, string) {
	limit = contract.ClampLimit(limit)
	offset := ParseOffsetCursor(cursor)
	if offset >= len(posts) {
		return []contract.EnrichedPost{}, ""
	}
	end := offset + limit
	nextCursor := ""
	if end < len(posts) {
		nextCursor = fmt.Sprintf("offset:%d", end)
	} else {
		end = len(posts)
	}
	out := make([]contract.EnrichedPost, end-offset)
	copy(out, posts[offset:end])
	return out, nextCursor
}

// NormalizeTimestamp formats common upstream timestamp encodings (RFC3339, unix seconds/ms) to RFC3339 UTC.
func NormalizeTimestamp(v any) string {
	switch tv := v.(type) {
	case string:
		s := strings.TrimSpace(tv)
		if s == "" {
			return ""
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if unix, err := strconv.ParseInt(s, 10, 64); err == nil {
			return formatUnixTimestamp(unix)
		}
		return ""
	case float64:
		if tv <= 0 {
			return ""
		}
		return formatUnixTimestamp(int64(tv))
	case int64:
		if tv <= 0 {
			return ""
		}
		return formatUnixTimestamp(tv)
	case int:
		if tv <= 0 {
			return ""
		}
		return formatUnixTimestamp(int64(tv))
	case json.Number:
		if unix, err := tv.Int64(); err == nil && unix > 0 {
			return formatUnixTimestamp(unix)
		}
		return ""
	default:
		return ""
	}
}

func formatUnixTimestamp(v int64) string {
	if v > 1_000_000_000_000 {
		return time.UnixMilli(v).UTC().Format(time.RFC3339)
	}
	return time.Unix(v, 0).UTC().Format(time.RFC3339)
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}
