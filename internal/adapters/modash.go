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

const DefaultModashBaseURL = "https://api.modash.io"

// ModashConfig configures the commercial Modash Discovery/Report API adapter.
type ModashConfig struct {
	APIKey  string
	BaseURL string
}

// ModashAdapter maps Modash Discovery/Report API responses into neutral /v1 DTOs.
type ModashAdapter struct {
	apiKey  string
	baseURL *url.URL
	http    *SafeHTTPClient
}

// NewModashFromEnv reads MODASH_API_KEY and optional MODASH_BASE_URL from the environment.
func NewModashFromEnv(opts ...SafeClientOption) (*ModashAdapter, error) {
	return NewModash(ModashConfig{
		APIKey:  os.Getenv("MODASH_API_KEY"),
		BaseURL: os.Getenv("MODASH_BASE_URL"),
	}, opts...)
}

// NewModash constructs a ModashAdapter, failing closed if MODASH_API_KEY is missing.
func NewModash(cfg ModashConfig, opts ...SafeClientOption) (*ModashAdapter, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, NewAdapterError(
			http.StatusServiceUnavailable,
			"missing_credentials",
			"modash adapter requires MODASH_API_KEY to be set",
		)
	}
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = DefaultModashBaseURL
	}
	client := NewSafeHTTPClient(opts...)
	u, err := client.ValidateBaseURL(rawBase)
	if err != nil {
		return nil, fmt.Errorf("modash base URL: %w", err)
	}
	return &ModashAdapter{
		apiKey:  apiKey,
		baseURL: u,
		http:    client,
	}, nil
}

// Name returns "modash".
func (a *ModashAdapter) Name() string {
	return "modash"
}

type modashReportResponse struct {
	Profile modashProfile `json:"profile"`
}

type modashProfile struct {
	UserID         string       `json:"userId"`
	Username       string       `json:"username"`
	FullName       string       `json:"fullname"`
	Bio            string       `json:"bio"`
	URL            string       `json:"url"`
	Picture        string       `json:"picture"`
	Followers      int          `json:"followers"`
	Following      int          `json:"following"`
	PostsCount     int          `json:"postsCount"`
	IsVerified     bool         `json:"isVerified"`
	Category       string       `json:"category"`
	EngagementRate *float64     `json:"engagementRate"`
	UpdatedAt      any          `json:"updatedAt"`
	RecentPosts    []modashPost `json:"recentPosts"`
	PopularPosts   []modashPost `json:"popularPosts"`
}

type modashPost struct {
	ID         string `json:"id"`
	PostID     string `json:"postId"`
	Username   string `json:"username"`
	Type       string `json:"type"`
	Text       string `json:"text"`
	Caption    string `json:"caption"`
	URL        string `json:"url"`
	Created    any    `json:"created"`
	Timestamp  any    `json:"timestamp"`
	Likes      *int   `json:"likes"`
	Comments   *int   `json:"comments"`
	Views      *int   `json:"views"`
	Replies    *int   `json:"replies"`
	Reposts    *int   `json:"reposts"`
	Quotes     *int   `json:"quotes"`
	ProductTyp string `json:"productType"`
}

type modashSearchResponse struct {
	Posts      []modashPost `json:"posts"`
	Items      []modashPost `json:"items"`
	NextCursor string       `json:"nextCursor"`
}

// LookupProfile fetches a Modash profile report and maps it to EnrichedProfile.
func (a *ModashAdapter) LookupProfile(ctx context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedProfile{}, err
	}
	endpoint := fmt.Sprintf("%s/v1/%s/profile/%s/report", a.baseURL.String(), url.PathEscape(req.Platform), url.PathEscape(req.Handle))
	_, body, err := a.http.Do(ctx, http.MethodGet, endpoint, map[string]string{
		"Authorization": "Bearer " + a.apiKey,
	}, nil, a.apiKey)
	if err != nil {
		return contract.EnrichedProfile{}, err
	}

	var raw modashReportResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return contract.EnrichedProfile{}, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "modash returned invalid JSON")
	}

	p := raw.Profile
	handle := req.Handle
	if nh, herr := contract.NormalizeHandle(p.Username); herr == nil {
		handle = nh
	}
	capturedAt := NormalizeTimestamp(p.UpdatedAt)
	if capturedAt == "" {
		capturedAt = time.Now().UTC().Format(time.RFC3339)
	}

	return contract.EnrichedProfile{
		Platform:          req.Platform,
		Handle:            handle,
		ExternalID:        strings.TrimSpace(p.UserID),
		Name:              strings.TrimSpace(p.FullName),
		Biography:         strings.TrimSpace(p.Bio),
		Website:           strings.TrimSpace(p.URL),
		ProfilePictureURL: strings.TrimSpace(p.Picture),
		FollowersCount:    max(0, p.Followers),
		FollowsCount:      max(0, p.Following),
		MediaCount:        max(0, p.PostsCount),
		Verified:          p.IsVerified,
		Category:          strings.TrimSpace(p.Category),
		EngagementRate:    p.EngagementRate,
		CapturedAt:        capturedAt,
	}, nil
}

// ListRecentPosts fetches recent posts from the Modash profile report and paginates them.
func (a *ModashAdapter) ListRecentPosts(ctx context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	endpoint := fmt.Sprintf("%s/v1/%s/profile/%s/report", a.baseURL.String(), url.PathEscape(req.Platform), url.PathEscape(req.Handle))
	_, body, err := a.http.Do(ctx, http.MethodGet, endpoint, map[string]string{
		"Authorization": "Bearer " + a.apiKey,
	}, nil, a.apiKey)
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}

	var raw modashReportResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return contract.EnrichedPostsPage{}, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "modash returned invalid JSON")
	}

	srcPosts := raw.Profile.RecentPosts
	if len(srcPosts) == 0 {
		srcPosts = raw.Profile.PopularPosts
	}
	normalized := make([]contract.EnrichedPost, 0, len(srcPosts))
	for i, mp := range srcPosts {
		normalized = append(normalized, normalizeModashPost(req.Platform, req.Handle, mp, i))
	}
	page, nextCursor := PaginatePosts(normalized, req.Limit, req.Cursor)
	return contract.EnrichedPostsPage{
		Platform:   req.Platform,
		Handle:     req.Handle,
		Posts:      page,
		NextCursor: nextCursor,
	}, nil
}

// SearchTopic calls Modash's search endpoint and normalizes matching posts.
func (a *ModashAdapter) SearchTopic(ctx context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	endpoint := fmt.Sprintf("%s/v1/%s/search", a.baseURL.String(), url.PathEscape(req.Platform))
	payload := map[string]any{
		"query":  req.Query,
		"limit":  req.Limit,
		"cursor": req.Cursor,
		"filter": map[string]any{
			"influencer": map[string]any{
				"relevance": []string{req.Query},
			},
		},
	}
	_, body, err := a.http.Do(ctx, http.MethodPost, endpoint, map[string]string{
		"Authorization": "Bearer " + a.apiKey,
	}, payload, a.apiKey)
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}

	var raw modashSearchResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return contract.EnrichedPostsPage{}, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "modash returned invalid JSON")
	}
	src := raw.Posts
	if len(src) == 0 {
		src = raw.Items
	}
	out := make([]contract.EnrichedPost, 0, min(len(src), req.Limit))
	for i, mp := range src {
		if len(out) >= req.Limit {
			break
		}
		out = append(out, normalizeModashPost(req.Platform, mp.Username, mp, i))
	}
	return contract.EnrichedPostsPage{
		Platform:   req.Platform,
		Query:      req.Query,
		Posts:      out,
		NextCursor: strings.TrimSpace(raw.NextCursor),
	}, nil
}

func normalizeModashPost(platform, defaultAuthor string, mp modashPost, idx int) contract.EnrichedPost {
	id := strings.TrimSpace(mp.ID)
	if id == "" {
		id = strings.TrimSpace(mp.PostID)
	}
	if id == "" {
		id = fmt.Sprintf("modash_%s_%d", platform, idx+1)
	}
	caption := strings.TrimSpace(mp.Caption)
	if caption == "" {
		caption = strings.TrimSpace(mp.Text)
	}
	author := strings.TrimSpace(mp.Username)
	if author == "" {
		author = defaultAuthor
	}
	ts := NormalizeTimestamp(mp.Created)
	if ts == "" {
		ts = NormalizeTimestamp(mp.Timestamp)
	}
	return contract.EnrichedPost{
		ID:               id,
		Platform:         platform,
		AuthorUsername:   author,
		MediaType:        strings.ToUpper(strings.TrimSpace(mp.Type)),
		MediaProductType: strings.ToUpper(strings.TrimSpace(mp.ProductTyp)),
		Caption:          caption,
		Permalink:        strings.TrimSpace(mp.URL),
		Timestamp:        ts,
		LikeCount:        mp.Likes,
		CommentsCount:    mp.Comments,
		ViewsCount:       mp.Views,
		RepliesCount:     mp.Replies,
		RepostsCount:     mp.Reposts,
		QuotesCount:      mp.Quotes,
	}
}
