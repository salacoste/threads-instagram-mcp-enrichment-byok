package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProfileLookupRequest_Validate(t *testing.T) {
	req := ProfileLookupRequest{Platform: " Instagram ", Handle: " @Example_Creator.1 "}
	if err := req.Validate(); err != nil {
		t.Fatalf("expected valid request, got %v", err)
	}
	if req.Platform != PlatformInstagram || req.Handle != "example_creator.1" {
		t.Fatalf("unexpected normalized values: %+v", req)
	}

	cases := []ProfileLookupRequest{
		{Platform: "tiktok", Handle: "example_creator"},
		{Platform: "instagram", Handle: ""},
		{Platform: "instagram", Handle: "invalid-hyphen"},
		{Platform: "threads", Handle: strings.Repeat("a", 31)},
	}
	for _, tc := range cases {
		if err := tc.Validate(); err == nil {
			t.Errorf("expected validation error for %+v", tc)
		}
	}
}

func TestRecentPostsRequest_Validate(t *testing.T) {
	req := RecentPostsRequest{Platform: "threads", Handle: "example_author", Limit: 0}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Limit != DefaultLimit {
		t.Fatalf("expected default limit %d, got %d", DefaultLimit, req.Limit)
	}

	reqOver := RecentPostsRequest{Platform: "instagram", Handle: "example_creator", Limit: 99}
	if err := reqOver.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reqOver.Limit != MaxLimit {
		t.Fatalf("expected clamped limit %d, got %d", MaxLimit, reqOver.Limit)
	}

	reqBadCursor := RecentPostsRequest{
		Platform: "instagram",
		Handle:   "example_creator",
		Cursor:   strings.Repeat("x", MaxCursorLength+1),
	}
	if err := reqBadCursor.Validate(); err == nil {
		t.Fatal("expected error for oversized cursor")
	}
}

func TestTopicSearchRequest_Validate(t *testing.T) {
	req := TopicSearchRequest{Platform: "threads", Query: "  creator workflow  ", Limit: 5}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Query != "creator workflow" || req.Limit != 5 {
		t.Fatalf("unexpected normalized request: %+v", req)
	}

	if err := (&TopicSearchRequest{Platform: "threads", Query: "   "}).Validate(); err == nil {
		t.Fatal("expected error for empty query")
	}
	if err := (&TopicSearchRequest{Platform: "threads", Query: strings.Repeat("q", MaxQueryLength+1)}).Validate(); err == nil {
		t.Fatal("expected error for oversized query")
	}
}

func TestDTOJSONFieldNamesMatchContract(t *testing.T) {
	prof := EnrichedProfile{
		Platform:          PlatformInstagram,
		Handle:            "example_creator",
		ExternalID:        "ext_1",
		Name:              "Example Creator",
		Biography:         "Bio text",
		Website:           "https://example.com",
		ProfilePictureURL: "https://cdn.example.com/avatar.jpg",
		FollowersCount:    100,
		FollowsCount:      20,
		MediaCount:        5,
		Verified:          true,
		Category:          "Digital Creator",
		EngagementRate:    Float64Ptr(0.05),
		CapturedAt:        "2026-12-29T18:00:00Z",
	}
	raw, err := json.Marshal(prof)
	if err != nil {
		t.Fatalf("marshal profile: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal profile map: %v", err)
	}
	requiredKeys := []string{
		"platform", "handle", "external_id", "name", "biography", "website",
		"profile_picture_url", "followers_count", "follows_count", "media_count",
		"verified", "category", "engagement_rate", "captured_at",
	}
	for _, k := range requiredKeys {
		if _, ok := m[k]; !ok {
			t.Errorf("missing expected profile JSON field %q", k)
		}
	}

	page := EnrichedPostsPage{
		Platform: PlatformThreads,
		Query:    "creator workflow",
		Posts: []EnrichedPost{
			{
				ID:               "th_1",
				Platform:         PlatformThreads,
				AuthorUsername:   "example_author",
				MediaType:        "TEXT",
				MediaProductType: "THREADS",
				Caption:          "Hello",
				Permalink:        "https://example.com/t/1",
				Timestamp:        "2026-12-29T11:00:00Z",
				LikeCount:        IntPtr(10),
				CommentsCount:    IntPtr(2),
				ViewsCount:       IntPtr(100),
				RepliesCount:     IntPtr(3),
				RepostsCount:     IntPtr(1),
				QuotesCount:      IntPtr(1),
			},
		},
		NextCursor: "",
	}
	rawPage, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("marshal page: %v", err)
	}
	var pm map[string]any
	if err := json.Unmarshal(rawPage, &pm); err != nil {
		t.Fatalf("unmarshal page map: %v", err)
	}
	if _, ok := pm["next_cursor"]; !ok {
		t.Error("expected next_cursor field to be present even when empty")
	}
}
