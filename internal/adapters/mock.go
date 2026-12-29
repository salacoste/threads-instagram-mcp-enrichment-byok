package adapters

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

// MockAdapter provides deterministic local fixtures for both instagram and threads
// so operators can test threads-instagram-mcp <-> sidecar integration in seconds
// with zero external credentials.
type MockAdapter struct {
	nowFn func() time.Time
}

// NewMock constructs a deterministic MockAdapter.
func NewMock() *MockAdapter {
	return &MockAdapter{
		nowFn: func() time.Time {
			return time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)
		},
	}
}

// Name returns "mock".
func (m *MockAdapter) Name() string {
	return "mock"
}

// LookupProfile returns a deterministic EnrichedProfile fixture.
func (m *MockAdapter) LookupProfile(_ context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedProfile{}, err
	}
	captured := m.nowFn().UTC().Format(time.RFC3339)

	if req.Handle == "example_creator" && req.Platform == contract.PlatformInstagram {
		return contract.EnrichedProfile{
			Platform:          contract.PlatformInstagram,
			Handle:            "example_creator",
			ExternalID:        "mock_ig_example_creator",
			Name:              "Example Creator",
			Biography:         "Creator economy benchmarks and production workflows.",
			Website:           "https://example.com",
			ProfilePictureURL: "https://cdn.example.com/avatars/example_creator.jpg",
			FollowersCount:    48200,
			FollowsCount:      310,
			MediaCount:        214,
			Verified:          true,
			Category:          "Digital Creator",
			EngagementRate:    contract.Float64Ptr(0.042),
			CapturedAt:        captured,
		}, nil
	}
	if req.Handle == "example_author" && req.Platform == contract.PlatformThreads {
		return contract.EnrichedProfile{
			Platform:          contract.PlatformThreads,
			Handle:            "example_author",
			ExternalID:        "mock_th_example_author",
			Name:              "Example Author",
			Biography:         "Daily publishing notes, batch filming systems, and audience retention.",
			Website:           "https://example.com/author",
			ProfilePictureURL: "https://cdn.example.com/avatars/example_author.jpg",
			FollowersCount:    19400,
			FollowsCount:      185,
			MediaCount:        340,
			Verified:          false,
			Category:          "Writer",
			EngagementRate:    contract.Float64Ptr(0.056),
			CapturedAt:        captured,
		}, nil
	}

	seed := deterministicSeed(req.Platform + ":" + req.Handle)
	followers := int(5000 + (seed % 95000))
	follows := int(120 + (seed % 600))
	media := int(45 + (seed % 400))
	eng := float64(25+(seed%55)) / 1000.0
	verified := seed%3 == 0

	return contract.EnrichedProfile{
		Platform:          req.Platform,
		Handle:            req.Handle,
		ExternalID:        fmt.Sprintf("mock_%s_%x", req.Platform[:2], seed),
		Name:              formatMockDisplayName(req.Handle),
		Biography:         fmt.Sprintf("Deterministic mock %s profile fixture for @%s.", req.Platform, req.Handle),
		Website:           fmt.Sprintf("https://example.com/%s", req.Handle),
		ProfilePictureURL: fmt.Sprintf("https://cdn.example.com/avatars/%s.jpg", req.Handle),
		FollowersCount:    followers,
		FollowsCount:      follows,
		MediaCount:        media,
		Verified:          verified,
		Category:          "Digital Creator",
		EngagementRate:    contract.Float64Ptr(eng),
		CapturedAt:        captured,
	}, nil
}

// ListRecentPosts returns deterministic paginated posts for the given platform and handle.
func (m *MockAdapter) ListRecentPosts(_ context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	all := m.buildHandlePosts(req.Platform, req.Handle)
	page, nextCursor := PaginatePosts(all, req.Limit, req.Cursor)
	return contract.EnrichedPostsPage{
		Platform:   req.Platform,
		Handle:     req.Handle,
		Posts:      page,
		NextCursor: nextCursor,
	}, nil
}

// SearchTopic returns deterministic paginated posts matching the topic query.
func (m *MockAdapter) SearchTopic(_ context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error) {
	if err := req.Validate(); err != nil {
		return contract.EnrichedPostsPage{}, err
	}
	all := m.buildTopicPosts(req.Platform, req.Query)
	page, nextCursor := PaginatePosts(all, req.Limit, req.Cursor)
	return contract.EnrichedPostsPage{
		Platform:   req.Platform,
		Query:      req.Query,
		Posts:      page,
		NextCursor: nextCursor,
	}, nil
}

func (m *MockAdapter) buildHandlePosts(platform, handle string) []contract.EnrichedPost {
	base := m.nowFn().UTC()
	seed := deterministicSeed(platform + ":posts:" + handle)
	const total = 15
	posts := make([]contract.EnrichedPost, 0, total)

	for i := 0; i < total; i++ {
		ts := base.Add(-time.Duration(i*18+3) * time.Hour).Format(time.RFC3339)
		likes := int(250 + ((seed + uint32(i*97)) % 2400))
		if platform == contract.PlatformInstagram {
			mediaType := "REELS"
			productType := "REELS"
			if i%3 == 1 {
				mediaType = "CAROUSEL_ALBUM"
				productType = "FEED"
			} else if i%3 == 2 {
				mediaType = "IMAGE"
				productType = "FEED"
			}
			comments := likes / 18
			views := likes * 21
			posts = append(posts, contract.EnrichedPost{
				ID:               fmt.Sprintf("mock_ig_%s_%03d", handle, i+1),
				Platform:         contract.PlatformInstagram,
				AuthorUsername:   handle,
				MediaType:        mediaType,
				MediaProductType: productType,
				Caption:          fmt.Sprintf("Creator workflow breakdown #%d by @%s: hooks, pacing, and lighting checklist.", i+1, handle),
				Permalink:        fmt.Sprintf("https://example.com/p/%s_%03d", handle, i+1),
				Timestamp:        ts,
				LikeCount:        contract.IntPtr(likes),
				CommentsCount:    contract.IntPtr(comments),
				ViewsCount:       contract.IntPtr(views),
			})
		} else {
			replies := likes / 7
			reposts := likes / 12
			quotes := likes / 28
			posts = append(posts, contract.EnrichedPost{
				ID:             fmt.Sprintf("mock_th_%s_%03d", handle, i+1),
				Platform:       contract.PlatformThreads,
				AuthorUsername: handle,
				MediaType:      "TEXT",
				Caption:        fmt.Sprintf("Weekly publishing note #%d from @%s on multi-channel creator ops.", i+1, handle),
				Permalink:      fmt.Sprintf("https://example.com/t/%s_%03d", handle, i+1),
				Timestamp:      ts,
				LikeCount:      contract.IntPtr(likes),
				RepliesCount:   contract.IntPtr(replies),
				RepostsCount:   contract.IntPtr(reposts),
				QuotesCount:    contract.IntPtr(quotes),
			})
		}
	}
	return posts
}

func (m *MockAdapter) buildTopicPosts(platform, query string) []contract.EnrichedPost {
	base := m.nowFn().UTC()
	seed := deterministicSeed(platform + ":topic:" + strings.ToLower(query))
	authors := []string{"example_author", "example_creator", "example_studio", "example_ops", "example_analyst"}
	const total = 12
	posts := make([]contract.EnrichedPost, 0, total)

	for i := 0; i < total; i++ {
		author := authors[(int(seed)+i)%len(authors)]
		ts := base.Add(-time.Duration(i*9+2) * time.Hour).Format(time.RFC3339)
		likes := int(140 + ((seed + uint32(i*71)) % 1500))

		if platform == contract.PlatformThreads {
			posts = append(posts, contract.EnrichedPost{
				ID:             fmt.Sprintf("mock_topic_th_%x_%02d", seed&0xffff, i+1),
				Platform:       contract.PlatformThreads,
				AuthorUsername: author,
				MediaType:      "TEXT",
				Caption:        fmt.Sprintf("Practical field notes on %s (entry #%d): repeatable templates and QA checks.", query, i+1),
				Permalink:      fmt.Sprintf("https://example.com/t/topic_%02d", i+1),
				Timestamp:      ts,
				LikeCount:      contract.IntPtr(likes),
				RepliesCount:   contract.IntPtr(likes / 6),
				RepostsCount:   contract.IntPtr(likes / 11),
				QuotesCount:    contract.IntPtr(likes / 25),
			})
		} else {
			posts = append(posts, contract.EnrichedPost{
				ID:               fmt.Sprintf("mock_topic_ig_%x_%02d", seed&0xffff, i+1),
				Platform:         contract.PlatformInstagram,
				AuthorUsername:   author,
				MediaType:        "REELS",
				MediaProductType: "REELS",
				Caption:          fmt.Sprintf("Short-form teardown on %s (#%d): retention benchmarks and framing tips.", query, i+1),
				Permalink:        fmt.Sprintf("https://example.com/p/topic_%02d", i+1),
				Timestamp:        ts,
				LikeCount:        contract.IntPtr(likes),
				CommentsCount:    contract.IntPtr(likes / 16),
				ViewsCount:       contract.IntPtr(likes * 19),
			})
		}
	}
	return posts
}

func deterministicSeed(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return h.Sum32()
}

func formatMockDisplayName(handle string) string {
	parts := strings.FieldsFunc(handle, func(r rune) bool {
		return r == '_' || r == '.'
	})
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	if len(parts) == 0 {
		return handle
	}
	return strings.Join(parts, " ")
}
