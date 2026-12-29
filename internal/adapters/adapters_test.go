package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

func TestMockAdapter_DeterministicAndPaginated(t *testing.T) {
	m := NewMock()
	ctx := context.Background()

	prof, err := m.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "@Example_Creator",
	})
	if err != nil {
		t.Fatalf("LookupProfile failed: %v", err)
	}
	if prof.Handle != "example_creator" || prof.FollowersCount != 48200 || !prof.Verified {
		t.Fatalf("unexpected example_creator fixture: %+v", prof)
	}

	page1, err := m.ListRecentPosts(ctx, contract.RecentPostsRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
		Limit:    5,
	})
	if err != nil {
		t.Fatalf("ListRecentPosts page1 failed: %v", err)
	}
	if len(page1.Posts) != 5 || page1.NextCursor != "offset:5" {
		t.Fatalf("unexpected page1: len=%d cursor=%q", len(page1.Posts), page1.NextCursor)
	}

	page2, err := m.ListRecentPosts(ctx, contract.RecentPostsRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
		Limit:    5,
		Cursor:   page1.NextCursor,
	})
	if err != nil {
		t.Fatalf("ListRecentPosts page2 failed: %v", err)
	}
	if len(page2.Posts) != 5 || page2.Posts[0].ID == page1.Posts[0].ID {
		t.Fatalf("expected distinct second page, got %+v", page2.Posts)
	}

	topic, err := m.SearchTopic(ctx, contract.TopicSearchRequest{
		Platform: contract.PlatformThreads,
		Query:    "creator workflow",
		Limit:    4,
	})
	if err != nil {
		t.Fatalf("SearchTopic failed: %v", err)
	}
	if len(topic.Posts) != 4 || topic.NextCursor != "offset:4" || topic.Platform != contract.PlatformThreads {
		t.Fatalf("unexpected topic page: %+v", topic)
	}
}

func TestModashAdapter_FullContractAndSecretRedaction(t *testing.T) {
	if _, err := NewModash(ModashConfig{}); err == nil {
		t.Fatal("expected Modash adapter to fail closed when MODASH_API_KEY is missing")
	}

	const testKey = "EXAMPLE_MODASH_SECRET_TOKEN"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instagram/profile/example_creator/report":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"profile": map[string]any{
					"userId":         "md_123",
					"username":       "example_creator",
					"fullname":       "Example Creator",
					"bio":            "Creator ops",
					"url":            "https://example.com",
					"picture":        "https://cdn.example.com/p.jpg",
					"followers":      55000,
					"following":      210,
					"postsCount":     120,
					"isVerified":     true,
					"category":       "Digital Creator",
					"engagementRate": 0.045,
					"updatedAt":      "2026-12-29T18:00:00Z",
					"recentPosts": []map[string]any{
						{
							"id":       "mp_1",
							"type":     "reels",
							"caption":  "First reel",
							"url":      "https://example.com/p/1",
							"created":  "2026-12-28T10:00:00Z",
							"likes":    1200,
							"comments": 44,
							"views":    25000,
						},
						{
							"id":       "mp_2",
							"type":     "image",
							"caption":  "Second post",
							"url":      "https://example.com/p/2",
							"created":  "2026-12-27T10:00:00Z",
							"likes":    800,
							"comments": 19,
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/threads/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"posts": []map[string]any{
					{
						"id":       "ms_1",
						"username": "example_author",
						"type":     "text",
						"text":     "Topic hit",
						"url":      "https://example.com/t/1",
						"created":  1767000000,
						"likes":    95,
						"replies":  12,
					},
				},
				"nextCursor": "modash_cursor_2",
			})
		case r.URL.Path == "/v1/instagram/profile/fail_leak/report":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upstream panic echoing key=" + testKey))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter, err := NewModash(ModashConfig{
		APIKey:  testKey,
		BaseURL: srv.URL,
	}, withAllowInsecureTestServer(true))
	if err != nil {
		t.Fatalf("NewModash failed: %v", err)
	}

	ctx := context.Background()
	prof, err := adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
	})
	if err != nil {
		t.Fatalf("LookupProfile failed: %v", err)
	}
	if prof.ExternalID != "md_123" || prof.FollowersCount != 55000 || prof.EngagementRate == nil || *prof.EngagementRate != 0.045 {
		t.Fatalf("unexpected profile: %+v", prof)
	}

	posts, err := adapter.ListRecentPosts(ctx, contract.RecentPostsRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
		Limit:    1,
	})
	if err != nil {
		t.Fatalf("ListRecentPosts failed: %v", err)
	}
	if len(posts.Posts) != 1 || posts.NextCursor != "offset:1" || posts.Posts[0].MediaType != "REELS" {
		t.Fatalf("unexpected posts page: %+v", posts)
	}

	topic, err := adapter.SearchTopic(ctx, contract.TopicSearchRequest{
		Platform: contract.PlatformThreads,
		Query:    "workflow",
		Limit:    5,
	})
	if err != nil {
		t.Fatalf("SearchTopic failed: %v", err)
	}
	if len(topic.Posts) != 1 || topic.NextCursor != "modash_cursor_2" {
		t.Fatalf("unexpected topic page: %+v", topic)
	}

	_, err = adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "fail_leak",
	})
	if err == nil {
		t.Fatal("expected error on 500 response")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("secret leaked in error message: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in error message: %s", err.Error())
	}
}

func TestHypeAuditorAdapter_ReportAndNotImplemented(t *testing.T) {
	if _, err := NewHypeAuditor(HypeAuditorConfig{AuthID: "EXAMPLE_ID"}); err == nil {
		t.Fatal("expected HypeAuditor to fail closed when API token is missing")
	}

	const authID = "EXAMPLE_HA_AUTH_ID"
	const token = "EXAMPLE_HA_API_TOKEN"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Id") != authID || r.Header.Get("X-Auth-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("username") == "error_case" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("failed auth=" + authID + " token=" + token))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": map[string]any{
				"user": map[string]any{
					"id":               "ha_99",
					"username":         "example_creator",
					"full_name":        "Example Creator",
					"about":            "Analytics bio",
					"website":          "https://example.com",
					"photo_url":        "https://cdn.example.com/ha.jpg",
					"followers_count":  88000,
					"followings_count": 320,
					"posts_count":      410,
					"is_verified":      true,
					"category_name":    "Creator",
					"er":               map[string]any{"value": 4.2},
					"updated_at":       "2026-12-29T18:00:00Z",
					"posts": []map[string]any{
						{
							"id":             "hap_1",
							"type":           "video",
							"caption":        "HA post 1",
							"url":            "https://example.com/p/hap1",
							"timestamp":      1767000000,
							"likes_count":    300,
							"comments_count": 21,
							"views_count":    5000,
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	adapter, err := NewHypeAuditor(HypeAuditorConfig{
		AuthID:   authID,
		APIToken: token,
		BaseURL:  srv.URL,
	}, withAllowInsecureTestServer(true))
	if err != nil {
		t.Fatalf("NewHypeAuditor failed: %v", err)
	}

	ctx := context.Background()
	prof, err := adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
	})
	if err != nil {
		t.Fatalf("LookupProfile failed: %v", err)
	}
	if prof.FollowersCount != 88000 || prof.EngagementRate == nil || *prof.EngagementRate != 0.042 {
		t.Fatalf("unexpected HypeAuditor profile: %+v", prof)
	}

	posts, err := adapter.ListRecentPosts(ctx, contract.RecentPostsRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
		Limit:    5,
	})
	if err != nil {
		t.Fatalf("ListRecentPosts failed: %v", err)
	}
	if len(posts.Posts) != 1 || posts.Posts[0].ID != "hap_1" {
		t.Fatalf("unexpected posts: %+v", posts)
	}

	_, err = adapter.SearchTopic(ctx, contract.TopicSearchRequest{
		Platform: contract.PlatformInstagram,
		Query:    "creator",
	})
	var aerr *AdapterError
	if !errors.As(err, &aerr) || aerr.Status != http.StatusNotImplemented {
		t.Fatalf("expected 501 AdapterError for SearchTopic, got %v", err)
	}

	_, err = adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformThreads,
		Handle:   "example_creator",
	})
	if !errors.As(err, &aerr) || aerr.Status != http.StatusNotImplemented {
		t.Fatalf("expected 501 AdapterError for threads platform, got %v", err)
	}

	_, err = adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "error_case",
	})
	if err == nil || strings.Contains(err.Error(), authID) || strings.Contains(err.Error(), token) {
		t.Fatalf("expected redacted credentials on upstream error, got: %v", err)
	}
}

func TestApifyAdapter_LicensedActorsOnlyAndNormalization(t *testing.T) {
	if _, err := NewApify(ApifyConfig{}); err == nil {
		t.Fatal("expected Apify adapter to fail closed when APIFY_API_TOKEN is missing")
	}

	const apiToken = "EXAMPLE_APIFY_TOKEN"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+apiToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v2/acts/example_org~licensed-profile-actor/run-sync-get-dataset-items":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":             "ap_77",
					"username":       "example_creator",
					"fullName":       "Example Apify",
					"biography":      "Licensed actor output",
					"externalUrl":    "https://example.com",
					"profilePicUrl":  "https://cdn.example.com/a.jpg",
					"followersCount": 12345,
					"followsCount":   222,
					"postsCount":     89,
					"verified":       true,
					"engagementRate": 0.031,
				},
			})
		case "/v2/acts/example_org~licensed-posts-actor/run-sync-get-dataset-items":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"shortCode":      "abc123",
					"ownerUsername":  "example_creator",
					"type":           "Video",
					"caption":        "Licensed post 1",
					"url":            "https://example.com/p/abc123",
					"timestamp":      "2026-12-28T12:00:00Z",
					"likesCount":     510,
					"commentsCount":  30,
					"videoViewCount": 9100,
				},
			})
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("unexpected token=" + apiToken))
		}
	}))
	defer srv.Close()

	adapter, err := NewApify(ApifyConfig{
		APIToken:     apiToken,
		BaseURL:      srv.URL,
		ProfileActor: "example_org/licensed-profile-actor",
		PostsActor:   "example_org/licensed-posts-actor",
		TopicActor:   "", // intentionally unset to verify fail-closed 501
	}, withAllowInsecureTestServer(true))
	if err != nil {
		t.Fatalf("NewApify failed: %v", err)
	}

	ctx := context.Background()
	prof, err := adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
	})
	if err != nil {
		t.Fatalf("LookupProfile failed: %v", err)
	}
	if prof.ExternalID != "ap_77" || prof.FollowersCount != 12345 || prof.MediaCount != 89 {
		t.Fatalf("unexpected profile: %+v", prof)
	}

	posts, err := adapter.ListRecentPosts(ctx, contract.RecentPostsRequest{
		Platform: contract.PlatformInstagram,
		Handle:   "example_creator",
		Limit:    5,
	})
	if err != nil {
		t.Fatalf("ListRecentPosts failed: %v", err)
	}
	if len(posts.Posts) != 1 || posts.Posts[0].ID != "abc123" || *posts.Posts[0].ViewsCount != 9100 {
		t.Fatalf("unexpected posts: %+v", posts)
	}

	_, err = adapter.SearchTopic(ctx, contract.TopicSearchRequest{
		Platform: contract.PlatformInstagram,
		Query:    "creator",
	})
	var aerr *AdapterError
	if !errors.As(err, &aerr) || aerr.Status != http.StatusNotImplemented {
		t.Fatalf("expected 501 when APIFY_TOPIC_ACTOR is unset, got %v", err)
	}
}

func TestDWHAdapter_BothPathStylesAndRedaction(t *testing.T) {
	if _, err := NewDWH(DWHConfig{}); err == nil {
		t.Fatal("expected DWH adapter to fail closed when DWH_BASE_URL is missing")
	}

	const bearer = "EXAMPLE_DWH_BEARER_TOKEN"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearer {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/gateway/profile":
			_ = json.NewEncoder(w).Encode(contract.EnrichedProfile{
				Platform:       contract.PlatformThreads,
				Handle:         "example_author",
				Name:           "DWH Author",
				FollowersCount: 7777,
			})
		case "/gateway/posts":
			_ = json.NewEncoder(w).Encode(contract.EnrichedPostsPage{
				Platform: contract.PlatformThreads,
				Handle:   "example_author",
				Posts: []contract.EnrichedPost{
					{ID: "dwh_1", Caption: "From Snowflake proxy"},
				},
				NextCursor: "dwh_next_2",
			})
		case "/gateway/topic":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("proxy error token=" + bearer))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter, err := NewDWH(DWHConfig{
		BaseURL:     srv.URL,
		BearerToken: bearer,
		PathPrefix:  "/gateway",
		PathStyle:   "short",
	}, withAllowInsecureTestServer(true))
	if err != nil {
		t.Fatalf("NewDWH failed: %v", err)
	}

	ctx := context.Background()
	prof, err := adapter.LookupProfile(ctx, contract.ProfileLookupRequest{
		Platform: contract.PlatformThreads,
		Handle:   "example_author",
	})
	if err != nil || prof.FollowersCount != 7777 {
		t.Fatalf("unexpected DWH profile result: %+v, err=%v", prof, err)
	}

	posts, err := adapter.ListRecentPosts(ctx, contract.RecentPostsRequest{
		Platform: contract.PlatformThreads,
		Handle:   "example_author",
		Limit:    10,
	})
	if err != nil || len(posts.Posts) != 1 || posts.NextCursor != "dwh_next_2" {
		t.Fatalf("unexpected DWH posts result: %+v, err=%v", posts, err)
	}

	_, err = adapter.SearchTopic(ctx, contract.TopicSearchRequest{
		Platform: contract.PlatformThreads,
		Query:    "analytics",
	})
	if err == nil || strings.Contains(err.Error(), bearer) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected redacted bearer on DWH error, got %v", err)
	}
}

func TestSafeHTTPClient_BlocksRedirectsOversizedAndHTTP(t *testing.T) {
	// Default client rejects http:// URLs.
	strictClient := NewSafeHTTPClient()
	if _, err := strictClient.ValidateBaseURL("http://api.example.com"); err == nil {
		t.Fatal("expected strict client to reject http:// base URL")
	}
	if _, err := strictClient.ValidateBaseURL("https://user:pass@api.example.com"); err == nil {
		t.Fatal("expected strict client to reject embedded credentials")
	}

	// Test server returning 302 redirect and oversized body.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/target", http.StatusFound)
		case "/oversized":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
		}
	}))
	defer srv.Close()

	testClient := NewSafeHTTPClient(withAllowInsecureTestServer(true), WithMaxBytes(1024))
	_, _, err := testClient.Do(context.Background(), http.MethodGet, srv.URL+"/redirect", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("expected redirect block error, got %v", err)
	}

	_, _, err = testClient.Do(context.Background(), http.MethodGet, srv.URL+"/oversized", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "maximum allowed size") {
		t.Fatalf("expected max-bytes error, got %v", err)
	}
}
