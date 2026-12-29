package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

const DefaultApifyBaseURL = "https://api.apify.com"

// ApifyConfig configures the licensed Apify Actor API adapter.
// Operators must explicitly supply their own licensed Actor IDs; none are hardcoded.
type ApifyConfig struct {
	APIToken     string
	BaseURL      string
	ProfileActor string
	PostsActor   string
	TopicActor   string
}

// ApifyAdapter invokes operator-configured Apify Actors via the synchronous
// dataset-items endpoint and normalizes results into /v1 DTOs.
type ApifyAdapter struct {
	apiToken     string
	baseURL      *url.URL
	profileActor string
	postsActor   string
	topicActor   string
	http         *SafeHTTPClient
}

// NewApifyFromEnv reads APIFY_* environment variables.
func NewApifyFromEnv(opts ...SafeClientOption) (*ApifyAdapter, error) {
	return NewApify(ApifyConfig{
		APIToken:     os.Getenv("APIFY_API_TOKEN"),
		BaseURL:      os.Getenv("APIFY_BASE_URL"),
		ProfileActor: os.Getenv("APIFY_PROFILE_ACTOR"),
		PostsActor:   os.Getenv("APIFY_POSTS_ACTOR"),
		TopicActor:   os.Getenv("APIFY_TOPIC_ACTOR"),
	}, opts...)
}

// NewApify constructs an ApifyAdapter, failing closed if APIFY_API_TOKEN is missing.
func NewApify(cfg ApifyConfig, opts ...SafeClientOption) (*ApifyAdapter, error) {
	token := strings.TrimSpace(cfg.APIToken)
	if token == "" {
		return nil, NewAdapterError(
			http.StatusServiceUnavailable,
			"missing_credentials",
			"apify adapter requires APIFY_API_TOKEN to be set",
		)
	}
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = DefaultApifyBaseURL
	}
	client := NewSafeHTTPClient(opts...)
	u, err := client.ValidateBaseURL(rawBase)
	if err != nil {
		return nil, fmt.Errorf("apify base URL: %w", err)
	}
	return &ApifyAdapter{
		apiToken:     token,
		baseURL:      u,
		profileActor: strings.TrimSpace(cfg.ProfileActor),
		postsActor:   strings.TrimSpace(cfg.PostsActor),
		topicActor:   strings.TrimSpace(cfg.TopicActor),
		http:         client,
	}, nil
}

// Name returns "apify".
func (a *ApifyAdapter) Name() string {
	return "apify"
}

// LookupProfile runs the operator-configured APIFY_PROFILE_ACTOR and normalizes the first item.
func (a *ApifyAdapter) LookupProfile(ctx context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedProfile{}, err
	}
	if a.profileActor == "" {
		return contract.EnrichedProfile{}, NewAdapterError(
			http.StatusNotImplemented,
			"actor_not_configured",
			"apify profile lookup requires operator-configured APIFY_PROFILE_ACTOR",
		)
	}

	items, err := a.runSyncDatasetItems(ctx, a.profileActor, map[string]any{
		"platform":  req.Platform,
		"handle":    req.Handle,
		"usernames": []string{req.Handle},
	})
	if err != nil {
		return contract.EnrichedProfile{}, err
	}
	if len(items) == 0 {
		return contract.EnrichedProfile{}, NewAdapterError(http.StatusNotFound, "not_found", "apify actor returned no profile items")
	}

	item := items[0]
	handle := req.Handle
	if candidate := firstString(item, "handle", "username"); candidate != "" {
		if nh, herr := contract.NormalizeHandle(candidate); herr == nil {
			handle = nh
		}
	}
	capturedAt := NormalizeTimestamp(firstAny(item, "captured_at", "capturedAt", "timestamp"))
	if capturedAt == "" {
		capturedAt = time.Now().UTC().Format(time.RFC3339)
	}

	return contract.EnrichedProfile{
		Platform:          req.Platform,
		Handle:            handle,
		ExternalID:        firstString(item, "external_id", "externalId", "id", "pk"),
		Name:              firstString(item, "name", "fullName", "full_name"),
		Biography:         firstString(item, "biography", "bio"),
		Website:           firstString(item, "website", "externalUrl", "external_url"),
		ProfilePictureURL: firstString(item, "profile_picture_url", "profilePicUrl", "profilePicUrlHD", "avatar"),
		FollowersCount:    max(0, firstInt(item, "followers_count", "followersCount", "followers")),
		FollowsCount:      max(0, firstInt(item, "follows_count", "followsCount", "followingCount", "following")),
		MediaCount:        max(0, firstInt(item, "media_count", "mediaCount", "postsCount", "posts_count")),
		Verified:          firstBool(item, "verified", "isVerified", "is_verified"),
		Category:          firstString(item, "category", "businessCategoryName", "categoryName"),
		EngagementRate:    firstFloatPtr(item, "engagement_rate", "engagementRate"),
		CapturedAt:        capturedAt,
	}, nil
}

// ListRecentPosts runs the operator-configured APIFY_POSTS_ACTOR and normalizes returned posts.
func (a *ApifyAdapter) ListRecentPosts(ctx context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	if a.postsActor == "" {
		return contract.EnrichedPostsPage{}, NewAdapterError(
			http.StatusNotImplemented,
			"actor_not_configured",
			"apify recent posts requires operator-configured APIFY_POSTS_ACTOR",
		)
	}

	items, err := a.runSyncDatasetItems(ctx, a.postsActor, map[string]any{
		"platform":     req.Platform,
		"handle":       req.Handle,
		"username":     req.Handle,
		"resultsLimit": req.Limit,
		"limit":        req.Limit,
		"cursor":       req.Cursor,
	})
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}

	normalized := normalizeApifyPosts(req.Platform, req.Handle, items)
	page, nextCursor := PaginatePosts(normalized, req.Limit, req.Cursor)
	return contract.EnrichedPostsPage{
		Platform:   req.Platform,
		Handle:     req.Handle,
		Posts:      page,
		NextCursor: nextCursor,
	}, nil
}

// SearchTopic runs the operator-configured APIFY_TOPIC_ACTOR and normalizes returned posts.
func (a *ApifyAdapter) SearchTopic(ctx context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	if a.topicActor == "" {
		return contract.EnrichedPostsPage{}, NewAdapterError(
			http.StatusNotImplemented,
			"actor_not_configured",
			"apify topic search requires operator-configured APIFY_TOPIC_ACTOR",
		)
	}

	items, err := a.runSyncDatasetItems(ctx, a.topicActor, map[string]any{
		"platform":     req.Platform,
		"query":        req.Query,
		"search":       req.Query,
		"resultsLimit": req.Limit,
		"limit":        req.Limit,
		"cursor":       req.Cursor,
	})
	if err != nil {
		return contract.EnrichedPostsPage{}, err
	}

	normalized := normalizeApifyPosts(req.Platform, "", items)
	page, nextCursor := PaginatePosts(normalized, req.Limit, req.Cursor)
	return contract.EnrichedPostsPage{
		Platform:   req.Platform,
		Query:      req.Query,
		Posts:      page,
		NextCursor: nextCursor,
	}, nil
}

func (a *ApifyAdapter) runSyncDatasetItems(ctx context.Context, actorID string, input map[string]any) ([]map[string]any, error) {
	// Apify accepts owner~actor-name in URL paths when configured as owner/actor-name.
	actorPath := strings.ReplaceAll(strings.TrimSpace(actorID), "/", "~")
	endpoint := fmt.Sprintf("%s/v2/acts/%s/run-sync-get-dataset-items", a.baseURL.String(), url.PathEscape(actorPath))

	_, body, err := a.http.Do(ctx, http.MethodPost, endpoint, map[string]string{
		"Authorization": "Bearer " + a.apiToken,
	}, input, a.apiToken)
	if err != nil {
		return nil, err
	}

	var items []map[string]any
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, NewAdapterError(http.StatusBadGateway, "upstream_invalid_json", "apify actor returned invalid JSON array")
	}
	return items, nil
}

func normalizeApifyPosts(platform, defaultAuthor string, items []map[string]any) []contract.EnrichedPost {
	out := make([]contract.EnrichedPost, 0, len(items))
	for i, item := range items {
		id := firstString(item, "id", "shortCode", "code", "postId", "pk")
		if id == "" {
			id = fmt.Sprintf("apify_%s_%d", platform, i+1)
		}
		author := firstString(item, "author_username", "ownerUsername", "username", "author")
		if author == "" {
			author = defaultAuthor
		}
		out = append(out, contract.EnrichedPost{
			ID:               id,
			Platform:         platform,
			AuthorUsername:   author,
			MediaType:        strings.ToUpper(firstString(item, "media_type", "mediaType", "type")),
			MediaProductType: strings.ToUpper(firstString(item, "media_product_type", "productType", "mediaProductType")),
			Caption:          firstString(item, "caption", "text", "body"),
			Permalink:        firstString(item, "permalink", "url", "postUrl"),
			Timestamp:        NormalizeTimestamp(firstAny(item, "timestamp", "takenAt", "taken_at", "createdAt")),
			LikeCount:        firstIntPtr(item, "like_count", "likesCount", "likeCount", "likes"),
			CommentsCount:    firstIntPtr(item, "comments_count", "commentsCount", "commentCount", "comments"),
			ViewsCount:       firstIntPtr(item, "views_count", "videoViewCount", "videoPlayCount", "viewsCount", "views"),
			RepliesCount:     firstIntPtr(item, "replies_count", "repliesCount", "replies"),
			RepostsCount:     firstIntPtr(item, "reposts_count", "repostsCount", "reposts"),
			QuotesCount:      firstIntPtr(item, "quotes_count", "quotesCount", "quotes"),
		})
	}
	return out
}

func firstAny(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch tv := v.(type) {
			case string:
				if s := strings.TrimSpace(tv); s != "" {
					return s
				}
			case float64:
				return strconv.FormatInt(int64(tv), 10)
			}
		}
	}
	return ""
}

func firstInt(m map[string]any, keys ...string) int {
	if p := firstIntPtr(m, keys...); p != nil {
		return *p
	}
	return 0
}

func firstIntPtr(m map[string]any, keys ...string) *int {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch tv := v.(type) {
		case float64:
			n := int(tv)
			return &n
		case int:
			n := tv
			return &n
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
				return &n
			}
		}
	}
	return nil
}

func firstFloatPtr(m map[string]any, keys ...string) *float64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch tv := v.(type) {
		case float64:
			f := tv
			return &f
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
				return &f
			}
		}
	}
	return nil
}

func firstBool(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}
