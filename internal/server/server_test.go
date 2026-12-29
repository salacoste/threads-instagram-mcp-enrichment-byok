package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/adapters"
	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

type oversizedAdapter struct{}

func (oversizedAdapter) Name() string { return "oversized" }
func (oversizedAdapter) LookupProfile(_ context.Context, req contract.ProfileLookupRequest) (contract.EnrichedProfile, error) {
	return contract.EnrichedProfile{
		Platform:  req.Platform,
		Handle:    req.Handle,
		Biography: strings.Repeat("x", contract.MaxResponseBytes+1024),
	}, nil
}
func (oversizedAdapter) ListRecentPosts(_ context.Context, req contract.RecentPostsRequest) (contract.EnrichedPostsPage, error) {
	return contract.EnrichedPostsPage{Platform: req.Platform, Handle: req.Handle, Posts: []contract.EnrichedPost{}}, nil
}
func (oversizedAdapter) SearchTopic(_ context.Context, req contract.TopicSearchRequest) (contract.EnrichedPostsPage, error) {
	return contract.EnrichedPostsPage{Platform: req.Platform, Query: req.Query, Posts: []contract.EnrichedPost{}}, nil
}

func TestServer_FailClosedStartupChecks(t *testing.T) {
	mock := adapters.NewMock()

	if _, err := New(Config{ListenAddr: "127.0.0.1:8787"}, mock); err == nil {
		t.Fatal("expected fail-closed startup without API key and without loopback opt-in")
	}

	if _, err := New(Config{
		ListenAddr:                  "0.0.0.0:8787",
		AllowUnauthenticatedLoopback: true,
	}, mock); err == nil {
		t.Fatal("expected fail-closed startup when --allow-unauthenticated-loopback is used on 0.0.0.0")
	}

	if _, err := New(Config{
		ListenAddr:                  "127.0.0.1:8787",
		AllowUnauthenticatedLoopback: true,
	}, mock); err != nil {
		t.Fatalf("expected loopback unauthenticated mode to succeed: %v", err)
	}
}

func TestServer_EndpointsAuthHeadersAndZeroSecretLogs(t *testing.T) {
	const testKey = "EXAMPLE_SIDECAR_BEARER_KEY"
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	srv, err := New(Config{
		ListenAddr:   "127.0.0.1:8787",
		APIKey:       testKey,
		RateLimitRPS: 100,
		Logger:       logger,
	}, adapters.NewMock())
	if err != nil {
		t.Fatalf("New server failed: %v", err)
	}
	h := srv.Handler()

	// 1. /healthz and /readyz work unauthenticated and carry security headers.
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", path, rec.Code)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("missing nosniff header on %s", path)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("missing Cache-Control: no-store on %s", path)
		}
	}

	// 2. Missing bearer returns 401.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/profile/lookup", strings.NewReader(`{"platform":"instagram","handle":"example_creator"}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer, got %d", rec.Code)
	}

	// 3. Wrong bearer returns 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/profile/lookup", strings.NewReader(`{"platform":"instagram","handle":"example_creator"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer EXAMPLE_WRONG_KEY")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong bearer, got %d", rec.Code)
	}

	// 4. Valid bearer succeeds on all three /v1 endpoints.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/profile/lookup", strings.NewReader(`{"platform":"instagram","handle":"example_creator"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("profile lookup status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prof contract.EnrichedProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil {
		t.Fatalf("unmarshal profile: %v", err)
	}
	if prof.Handle != "example_creator" || prof.FollowersCount != 48200 {
		t.Fatalf("unexpected profile: %+v", prof)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/posts/recent", strings.NewReader(`{"platform":"instagram","handle":"example_creator","limit":3}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("recent posts status=%d body=%s", rec.Code, rec.Body.String())
	}
	var postsPage contract.EnrichedPostsPage
	if err := json.Unmarshal(rec.Body.Bytes(), &postsPage); err != nil {
		t.Fatalf("unmarshal recent posts: %v", err)
	}
	if len(postsPage.Posts) != 3 || postsPage.NextCursor == "" {
		t.Fatalf("unexpected posts page: %+v", postsPage)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/topic/search", strings.NewReader(`{"platform":"threads","query":"creator workflow","limit":2}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("topic search status=%d body=%s", rec.Code, rec.Body.String())
	}
	var topicPage contract.EnrichedPostsPage
	if err := json.Unmarshal(rec.Body.Bytes(), &topicPage); err != nil {
		t.Fatalf("unmarshal topic page: %v", err)
	}
	if len(topicPage.Posts) != 2 || topicPage.Query != "creator workflow" {
		t.Fatalf("unexpected topic page: %+v", topicPage)
	}

	// 5. Verify structured logs never contain the bearer key.
	if strings.Contains(logBuf.String(), testKey) {
		t.Fatalf("API key leaked into server logs: %s", logBuf.String())
	}
}

func TestServer_RequestCapResponseCapAndRateLimit(t *testing.T) {
	const testKey = "EXAMPLE_CAP_KEY"

	// Oversized request (> 64 KiB) returns 413.
	srv, err := New(Config{
		ListenAddr:     "127.0.0.1:8787",
		APIKey:         testKey,
		RateLimitRPS:   1,
		RateLimitBurst: 2,
	}, adapters.NewMock())
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	h := srv.Handler()

	bigBody := `{"platform":"threads","query":"` + strings.Repeat("a", contract.MaxRequestBytes+100) + `"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/topic/search", strings.NewReader(bigBody))
	req.RemoteAddr = "127.0.0.1:50001"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized request, got %d", rec.Code)
	}

	// Second request consumes remaining burst; third triggers 429.
	for i, want := range []int{http.StatusOK, http.StatusTooManyRequests} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/v1/profile/lookup", strings.NewReader(`{"platform":"instagram","handle":"example_creator"}`))
		req.RemoteAddr = "127.0.0.1:50001"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testKey)
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("rate-limit request %d: got %d, want %d", i, rec.Code, want)
		}
	}

	// Oversized response (> 2 MiB) returns 502.
	overSrv, err := New(Config{
		ListenAddr:   "127.0.0.1:8787",
		APIKey:       testKey,
		RateLimitRPS: 100,
	}, oversizedAdapter{})
	if err != nil {
		t.Fatalf("New oversized server failed: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/profile/lookup", strings.NewReader(`{"platform":"instagram","handle":"example_creator"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testKey)
	overSrv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for response > 2 MiB, got %d", rec.Code)
	}
}
