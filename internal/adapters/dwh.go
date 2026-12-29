package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

// DWHConfig configures the generic internal Data Warehouse / REST API Gateway adapter.
type DWHConfig struct {
	BaseURL             string
	BearerToken         string
	PathPrefix          string
	PathStyle           string // "v1" (default: /v1/profile/lookup, /v1/posts/recent, /v1/topic/search) or "short" (/profile, /posts, /topic)
	AllowPrivateNetwork bool
}

// DWHAdapter forwards requests to an operator's internal Data Warehouse REST proxy
// (for example Snowflake, BigQuery, or ClickHouse HTTP gateways) and normalizes
// responses into neutral /v1 DTOs.
type DWHAdapter struct {
	baseURL     *url.URL
	bearerToken string
	pathPrefix  string
	pathStyle   string
	http        *SafeHTTPClient
}

// NewDWHFromEnv reads DWH_* environment variables.
func NewDWHFromEnv(opts ...SafeClientOption) (*DWHAdapter, error) {
	return NewDWH(DWHConfig{
		BaseURL:             os.Getenv("DWH_BASE_URL"),
		BearerToken:         os.Getenv("DWH_BEARER_TOKEN"),
		PathPrefix:          os.Getenv("DWH_PATH_PREFIX"),
		PathStyle:           os.Getenv("DWH_PATH_STYLE"),
		AllowPrivateNetwork: envBool("DWH_ALLOW_PRIVATE_NETWORK"),
	}, opts...)
}

// NewDWH constructs a DWHAdapter, failing closed if DWH_BASE_URL is missing or invalid.
func NewDWH(cfg DWHConfig, opts ...SafeClientOption) (*DWHAdapter, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		return nil, NewAdapterError(
			http.StatusServiceUnavailable,
			"missing_credentials",
			"dwh adapter requires DWH_BASE_URL to be set",
		)
	}
	allOpts := make([]SafeClientOption, 0, len(opts)+1)
	if cfg.AllowPrivateNetwork {
		allOpts = append(allOpts, WithAllowPrivateIPs(true))
	}
	allOpts = append(allOpts, opts...)

	client := NewSafeHTTPClient(allOpts...)
	u, err := client.ValidateBaseURL(rawBase)
	if err != nil {
		return nil, fmt.Errorf("dwh base URL: %w", err)
	}
	style := strings.ToLower(strings.TrimSpace(cfg.PathStyle))
	if style == "" {
		style = "v1"
	}
	if style != "v1" && style != "short" {
		return nil, fmt.Errorf("unsupported DWH_PATH_STYLE %q; allowed: v1, short", cfg.PathStyle)
	}
	prefix := strings.TrimRight(strings.TrimSpace(cfg.PathPrefix), "/")
	if prefix != "" && !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}

	return &DWHAdapter{
		baseURL:     u,
		bearerToken: strings.TrimSpace(cfg.BearerToken),
		pathPrefix:  prefix,
		pathStyle:   style,
		http:        client,
	}, nil
}

// Name returns "dwh".
func (a *DWHAdapter) Name() string {
	return "dwh"
}

// LookupProfile calls the configured DWH profile endpoint and normalizes the response.
func (a *DWHAdapter) LookupProfile(ctx context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedProfile{}, err
	}
	path := "/v1/profile/lookup"
	if a.pathStyle == "short" {
		path = "/profile"
	}
	endpoint := a.baseURL.String() + a.pathPrefix + path
	_, body, err := a.http.Do(ctx, http.MethodPost, endpoint, a.headers(), req, a.bearerToken)
	if err != nil {
		return contract.EnrichedProfile{}, err
	}

	var out contract.EnrichedProfile
	if err := json.Unmarshal(body, &out); err != nil {
		return contract.EnrichedProfile{}, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "dwh gateway returned invalid JSON")
	}
	out.Platform = req.Platform
	if nh, herr := contract.NormalizeHandle(out.Handle); herr == nil {
		out.Handle = nh
	} else {
		out.Handle = req.Handle
	}
	out.FollowersCount = max(0, out.FollowersCount)
	out.FollowsCount = max(0, out.FollowsCount)
	out.MediaCount = max(0, out.MediaCount)
	if out.CapturedAt == "" {
		out.CapturedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return out, nil
}

// ListRecentPosts calls the configured DWH recent posts endpoint and normalizes the response.
func (a *DWHAdapter) ListRecentPosts(ctx context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	path := "/v1/posts/recent"
	if a.pathStyle == "short" {
		path = "/posts"
	}
	endpoint := a.baseURL.String() + a.pathPrefix + path
	_, body, err := a.http.Do(ctx, http.MethodPost, endpoint, a.headers(), req, a.bearerToken)
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	return a.decodePostsPage(body, req.Platform, req.Handle, "", req.Limit)
}

// SearchTopic calls the configured DWH topic search endpoint and normalizes the response.
func (a *DWHAdapter) SearchTopic(ctx context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	path := "/v1/topic/search"
	if a.pathStyle == "short" {
		path = "/topic"
	}
	endpoint := a.baseURL.String() + a.pathPrefix + path
	_, body, err := a.http.Do(ctx, http.MethodPost, endpoint, a.headers(), req, a.bearerToken)
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	return a.decodePostsPage(body, req.Platform, "", req.Query, req.Limit)
}

func (a *DWHAdapter) headers() map[string]string {
	if a.bearerToken == "" {
		return nil
	}
	return map[string]string{
		"Authorization": "Bearer " + a.bearerToken,
	}
}

func (a *DWHAdapter) decodePostsPage(body []byte, platform, handle, query string, limit int) (contract.EnrichedPostsPage, error) {
	var page contract.EnrichedPostsPage
	if err := json.Unmarshal(body, &page); err != nil {
		return contract.EnrichedPostsPage{}, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "dwh gateway returned invalid JSON")
	}
	page.Platform = platform
	if handle != "" {
		page.Handle = handle
	}
	if query != "" {
		page.Query = query
	}
	if page.Posts == nil {
		page.Posts = []contract.EnrichedPost{}
	}
	if len(page.Posts) > limit {
		page.Posts = page.Posts[:limit]
	}
	for i := range page.Posts {
		if page.Posts[i].Platform == "" {
			page.Posts[i].Platform = platform
		}
		if page.Posts[i].AuthorUsername == "" && handle != "" {
			page.Posts[i].AuthorUsername = handle
		}
	}
	return page, nil
}
