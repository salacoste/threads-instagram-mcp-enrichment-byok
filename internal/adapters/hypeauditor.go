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

const DefaultHypeAuditorBaseURL = "https://hypeauditor.com/api/method"

// HypeAuditorConfig configures the commercial HypeAuditor Report API adapter.
type HypeAuditorConfig struct {
	AuthID   string
	APIToken string
	BaseURL  string
}

// HypeAuditorAdapter normalizes HypeAuditor Report API payloads into /v1 DTOs.
type HypeAuditorAdapter struct {
	authID   string
	apiToken string
	baseURL  *url.URL
	http     *SafeHTTPClient
}

// NewHypeAuditorFromEnv reads HYPEAUDITOR_AUTH_ID, HYPEAUDITOR_API_TOKEN, and HYPEAUDITOR_BASE_URL.
func NewHypeAuditorFromEnv(opts ...SafeClientOption) (*HypeAuditorAdapter, error) {
	return NewHypeAuditor(HypeAuditorConfig{
		AuthID:   os.Getenv("HYPEAUDITOR_AUTH_ID"),
		APIToken: os.Getenv("HYPEAUDITOR_API_TOKEN"),
		BaseURL:  os.Getenv("HYPEAUDITOR_BASE_URL"),
	}, opts...)
}

// NewHypeAuditor constructs a HypeAuditorAdapter, failing closed if credentials are missing.
func NewHypeAuditor(cfg HypeAuditorConfig, opts ...SafeClientOption) (*HypeAuditorAdapter, error) {
	authID := strings.TrimSpace(cfg.AuthID)
	apiToken := strings.TrimSpace(cfg.APIToken)
	if authID == "" || apiToken == "" {
		return nil, NewAdapterError(
			http.StatusServiceUnavailable,
			"missing_credentials",
			"hypeauditor adapter requires both HYPEAUDITOR_AUTH_ID and HYPEAUDITOR_API_TOKEN",
		)
	}
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = DefaultHypeAuditorBaseURL
	}
	client := NewSafeHTTPClient(opts...)
	u, err := client.ValidateBaseURL(rawBase)
	if err != nil {
		return nil, fmt.Errorf("hypeauditor base URL: %w", err)
	}
	return &HypeAuditorAdapter{
		authID:   authID,
		apiToken: apiToken,
		baseURL:  u,
		http:     client,
	}, nil
}

// Name returns "hypeauditor".
func (a *HypeAuditorAdapter) Name() string {
	return "hypeauditor"
}

type hypeAuditorReportResp struct {
	Result struct {
		User struct {
			ID               string            `json:"id"`
			Username         string            `json:"username"`
			FullName         string            `json:"full_name"`
			About            string            `json:"about"`
			Website          string            `json:"website"`
			PhotoURL         string            `json:"photo_url"`
			FollowersCount   int               `json:"followers_count"`
			FollowingsCount  int               `json:"followings_count"`
			PostsCount       int               `json:"posts_count"`
			IsVerified       bool              `json:"is_verified"`
			CategoryName     string            `json:"category_name"`
			ER               *hypeAuditorMetric `json:"er"`
			UpdatedAt        any               `json:"updated_at"`
			Posts            []hypeAuditorPost `json:"posts"`
		} `json:"user"`
	} `json:"result"`
}

type hypeAuditorMetric struct {
	Value float64 `json:"value"`
}

type hypeAuditorPost struct {
	ID            string `json:"id"`
	Code          string `json:"code"`
	Type          string `json:"type"`
	Caption       string `json:"caption"`
	Text          string `json:"text"`
	URL           string `json:"url"`
	Timestamp     any    `json:"timestamp"`
	LikesCount    *int   `json:"likes_count"`
	CommentsCount *int   `json:"comments_count"`
	ViewsCount    *int   `json:"views_count"`
}

// LookupProfile calls HypeAuditor's auditor.report endpoint for Instagram profiles.
func (a *HypeAuditorAdapter) LookupProfile(ctx context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedProfile{}, err
	}
	if req.Platform != contract.PlatformInstagram {
		return contract.EnrichedProfile{}, NewAdapterError(
			http.StatusNotImplemented,
			"unsupported_platform",
			fmt.Sprintf("hypeauditor report API does not support platform %q", req.Platform),
		)
	}

	raw, err := a.fetchReport(ctx, req.Handle)
	if err != nil {
		return contract.EnrichedProfile{}, err
	}
	u := raw.Result.User
	handle := req.Handle
	if nh, herr := contract.NormalizeHandle(u.Username); herr == nil {
		handle = nh
	}
	var engRate *float64
	if u.ER != nil {
		// HypeAuditor often reports ER as percentage (e.g. 4.2 -> 0.042); normalize if > 1.
		val := u.ER.Value
		if val > 1.0 {
			val = val / 100.0
		}
		engRate = contract.Float64Ptr(val)
	}
	capturedAt := NormalizeTimestamp(u.UpdatedAt)
	if capturedAt == "" {
		capturedAt = time.Now().UTC().Format(time.RFC3339)
	}

	return contract.EnrichedProfile{
		Platform:          contract.PlatformInstagram,
		Handle:            handle,
		ExternalID:        strings.TrimSpace(u.ID),
		Name:              strings.TrimSpace(u.FullName),
		Biography:         strings.TrimSpace(u.About),
		Website:           strings.TrimSpace(u.Website),
		ProfilePictureURL: strings.TrimSpace(u.PhotoURL),
		FollowersCount:    max(0, u.FollowersCount),
		FollowsCount:      max(0, u.FollowingsCount),
		MediaCount:        max(0, u.PostsCount),
		Verified:          u.IsVerified,
		Category:          strings.TrimSpace(u.CategoryName),
		EngagementRate:    engRate,
		CapturedAt:        capturedAt,
	}, nil
}

// ListRecentPosts extracts recent posts from HypeAuditor's auditor.report response.
func (a *HypeAuditorAdapter) ListRecentPosts(ctx context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	if req.Platform != contract.PlatformInstagram {
		return contract.EnrichedPostsPage{}, NewAdapterError(
			http.StatusNotImplemented,
			"unsupported_platform",
			fmt.Sprintf("hypeauditor report API does not support platform %q", req.Platform),
		)
	}

	raw, err := a.fetchReport(ctx, req.Handle)
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	all := make([]contract.EnrichedPost, 0, len(raw.Result.User.Posts))
	for i, hp := range raw.Result.User.Posts {
		id := strings.TrimSpace(hp.ID)
		if id == "" {
			id = strings.TrimSpace(hp.Code)
		}
		if id == "" {
			id = fmt.Sprintf("ha_%s_%d", req.Handle, i+1)
		}
		caption := strings.TrimSpace(hp.Caption)
		if caption == "" {
			caption = strings.TrimSpace(hp.Text)
		}
		all = append(all, contract.EnrichedPost{
			ID:             id,
			Platform:       contract.PlatformInstagram,
			AuthorUsername: req.Handle,
			MediaType:      strings.ToUpper(strings.TrimSpace(hp.Type)),
			Caption:        caption,
			Permalink:      strings.TrimSpace(hp.URL),
			Timestamp:      NormalizeTimestamp(hp.Timestamp),
			LikeCount:      hp.LikesCount,
			CommentsCount:  hp.CommentsCount,
			ViewsCount:     hp.ViewsCount,
		})
	}
	page, nextCursor := PaginatePosts(all, req.Limit, req.Cursor)
	return contract.EnrichedPostsPage{
		Platform:   contract.PlatformInstagram,
		Handle:     req.Handle,
		Posts:      page,
		NextCursor: nextCursor,
	}, nil
}

// SearchTopic returns 501 Not Implemented because HypeAuditor Report API does not expose topic search.
func (a *HypeAuditorAdapter) SearchTopic(_ context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	return contract.EnrichedPostsPage{}, NewAdapterError(
		http.StatusNotImplemented,
		"not_implemented",
		"hypeauditor report API does not support topic/keyword post search",
	)
}

func (a *HypeAuditorAdapter) fetchReport(ctx context.Context, handle string) (hypeAuditorReportResp, error) {
	q := url.Values{}
	q.Set("username", handle)
	q.Set("features", "posts")
	endpoint := fmt.Sprintf("%s/auditor.report?%s", a.baseURL.String(), q.Encode())

	_, body, err := a.http.Do(ctx, http.MethodGet, endpoint, map[string]string{
		"X-Auth-Id":    a.authID,
		"X-Auth-Token": a.apiToken,
	}, nil, a.authID, a.apiToken)
	if err != nil {
		return hypeAuditorReportResp{}, err
	}
	var raw hypeAuditorReportResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return hypeAuditorReportResp{}, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "hypeauditor returned invalid JSON")
	}
	return raw, nil
}
