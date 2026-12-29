package server

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/adapters"
	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/contract"
)

// Config controls the hardened /v1 HTTP sidecar server.
type Config struct {
	ListenAddr                  string
	APIKey                      string
	AllowUnauthenticatedLoopback bool
	RateLimitRPS                float64
	RateLimitBurst              int
	TLSCertFile                 string
	TLSKeyFile                  string
	Logger                      *slog.Logger
}

// Server serves the neutral /v1 JSON HTTP enrichment contract.
type Server struct {
	cfg     Config
	adapter adapters.Adapter
	logger  *slog.Logger
	limiter *ipRateLimiter
	mux     *http.ServeMux
}

// New validates cfg (failing closed if auth is missing on non-loopback or without
// explicit loopback opt-in) and constructs a Server.
func New(cfg Config, adapter adapters.Adapter) (*Server, error) {
	if adapter == nil {
		return nil, errors.New("adapter is required")
	}
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = "127.0.0.1:8787"
	}
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)

	if cfg.APIKey == "" {
		if !cfg.AllowUnauthenticatedLoopback {
			return nil, errors.New("API key is required (--api-key-env, --api-key-file, or --api-key-stdin); refusing to start unauthenticated unless --allow-unauthenticated-loopback is set on a loopback address")
		}
		if !IsLoopbackListenAddr(cfg.ListenAddr) {
			return nil, fmt.Errorf("--allow-unauthenticated-loopback is forbidden on non-loopback listen address %q", cfg.ListenAddr)
		}
	}

	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return nil, errors.New("both --tls-cert and --tls-key must be provided together")
	}

	if cfg.RateLimitRPS <= 0 {
		cfg.RateLimitRPS = 10
	}
	if cfg.RateLimitBurst <= 0 {
		cfg.RateLimitBurst = int(math.Max(1, math.Ceil(cfg.RateLimitRPS*2)))
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	s := &Server{
		cfg:     cfg,
		adapter: adapter,
		logger:  logger,
		limiter: newIPRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst),
		mux:     http.NewServeMux(),
	}
	s.routes()
	return s, nil
}

// Handler returns the root http.Handler with security headers, rate limiting, and logging.
func (s *Server) Handler() http.Handler {
	return s.withSecurityHeaders(s.withRequestLogging(s.mux))
}

// Run starts the HTTP/HTTPS server and performs a graceful shutdown when ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	httpSrv := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if s.cfg.TLSCertFile != "" {
		httpSrv.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.ListenAddr, err)
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("sidecar server listening",
			"listen", ln.Addr().String(),
			"adapter", s.adapter.Name(),
			"auth_enabled", s.cfg.APIKey != "",
			"tls_enabled", s.cfg.TLSCertFile != "",
			"rate_limit_rps", s.cfg.RateLimitRPS,
		)
		var serveErr error
		if s.cfg.TLSCertFile != "" {
			serveErr = httpSrv.ServeTLS(ln, s.cfg.TLSCertFile, s.cfg.TLSKeyFile)
		} else {
			serveErr = httpSrv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.logger.Info("shutting down sidecar server")
		if serr := httpSrv.Shutdown(shutCtx); serr != nil {
			return fmt.Errorf("graceful shutdown: %w", serr)
		}
		return <-errCh
	case err := <-errCh:
		return err
	}
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mux.Handle("POST /v1/profile/lookup", s.withRateLimit(s.withBearerAuth(http.HandlerFunc(s.handleProfileLookup))))
	s.mux.Handle("POST /v1/posts/recent", s.withRateLimit(s.withBearerAuth(http.HandlerFunc(s.handleRecentPosts))))
	s.mux.Handle("POST /v1/topic/search", s.withRateLimit(s.withBearerAuth(http.HandlerFunc(s.handleTopicSearch))))
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"adapter": s.adapter.Name(),
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ready",
		"adapter": s.adapter.Name(),
	})
}

func (s *Server) handleProfileLookup(w http.ResponseWriter, r *http.Request) {
	var req contract.ProfileLookupRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		s.writeError(w, err)
		return
	}
	res, err := s.adapter.LookupProfile(r.Context(), req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRecentPosts(w http.ResponseWriter, r *http.Request) {
	var req contract.RecentPostsRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		s.writeError(w, err)
		return
	}
	res, err := s.adapter.ListRecentPosts(r.Context(), req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if res.Posts == nil {
		res.Posts = []contract.EnrichedPost{}
	}
	s.writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleTopicSearch(w http.ResponseWriter, r *http.Request) {
	var req contract.TopicSearchRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		s.writeError(w, err)
		return
	}
	res, err := s.adapter.SearchTopic(r.Context(), req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if res.Posts == nil {
		res.Posts = []contract.EnrichedPost{}
	}
	s.writeJSON(w, http.StatusOK, res)
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		if !strings.HasPrefix(strings.ToLower(ct), "application/json") {
			s.writeJSON(w, http.StatusUnsupportedMediaType, contract.ErrorResponse{
				Error: "Content-Type must be application/json",
				Code:  "unsupported_media_type",
			})
			return false
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, contract.MaxRequestBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, contract.ErrorResponse{
				Error: fmt.Sprintf("request body exceeds maximum size of %d bytes", contract.MaxRequestBytes),
				Code:  "payload_too_large",
			})
			return false
		}
		s.writeJSON(w, http.StatusBadRequest, contract.ErrorResponse{
			Error: "invalid JSON request body",
			Code:  "invalid_json",
		})
		return false
	}
	// Reject trailing non-whitespace JSON tokens.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		s.writeJSON(w, http.StatusBadRequest, contract.ErrorResponse{
			Error: "request body must contain a single JSON object",
			Code:  "invalid_json",
		})
		return false
	}
	return true
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	var verr *contract.ValidationError
	if errors.As(err, &verr) {
		s.writeJSON(w, http.StatusBadRequest, contract.ErrorResponse{
			Error:   verr.Error(),
			Code:    "invalid_argument",
			Details: map[string]any{"field": verr.Field},
		})
		return
	}
	var aerr *adapters.AdapterError
	if errors.As(err, &aerr) {
		status := aerr.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		s.writeJSON(w, status, contract.ErrorResponse{
			Error: adapters.RedactSecrets(aerr.Message, s.cfg.APIKey),
			Code:  aerr.Code,
		})
		return
	}
	s.writeJSON(w, http.StatusBadGateway, contract.ErrorResponse{
		Error: "upstream enrichment request failed",
		Code:  "upstream_error",
	})
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal serialization error","code":"internal_error"}`))
		return
	}
	if len(encoded) > contract.MaxResponseBytes {
		s.logger.Warn("response exceeded 2 MiB contract cap", "bytes", len(encoded))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"enrichment response exceeded 2 MiB contract limit","code":"response_too_large"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withBearerAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.APIKey == "" {
			next.ServeHTTP(w, r)
			return
		}
		authHeader := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(authHeader, prefix) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="byok-enrichment"`)
			s.writeJSON(w, http.StatusUnauthorized, contract.ErrorResponse{
				Error: "missing or invalid Authorization bearer token",
				Code:  "unauthorized",
			})
			return
		}
		provided := strings.TrimPrefix(authHeader, prefix)
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.cfg.APIKey)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="byok-enrichment"`)
			s.writeJSON(w, http.StatusUnauthorized, contract.ErrorResponse{
				Error: "invalid bearer token",
				Code:  "unauthorized",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withRateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := extractClientIP(r.RemoteAddr)
		if !s.limiter.allow(ip, time.Now()) {
			w.Header().Set("Retry-After", "1")
			s.writeJSON(w, http.StatusTooManyRequests, contract.ErrorResponse{
				Error: "rate limit exceeded",
				Code:  "rate_limited",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	n, err := sr.ResponseWriter.Write(b)
	sr.bytes += n
	return n, err
}

func (s *Server) withRequestLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.logger.Info("http_request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"bytes", rec.bytes,
			"duration_ms", time.Since(start).Milliseconds(),
			"remote_ip", extractClientIP(r.RemoteAddr),
		)
	})
}

// IsLoopbackListenAddr reports whether listenAddr binds strictly to loopback (127.0.0.1, ::1, or localhost).
func IsLoopbackListenAddr(listenAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().IsLoopback()
	}
	return false
}

func extractClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		return strings.TrimSpace(remoteAddr)
	}
	return host
}

type tokenBucket struct {
	tokens   float64
	lastSeen time.Time
}

type ipRateLimiter struct {
	mu          sync.Mutex
	rps         float64
	burst       float64
	buckets     map[string]*tokenBucket
	lastCleanup time.Time
}

func newIPRateLimiter(rps float64, burst int) *ipRateLimiter {
	return &ipRateLimiter{
		rps:         rps,
		burst:       float64(burst),
		buckets:     make(map[string]*tokenBucket),
		lastCleanup: time.Now(),
	}
}

func (l *ipRateLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastCleanup) > 5*time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.lastSeen) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastCleanup = now
	}

	b, ok := l.buckets[ip]
	if !ok {
		b = &tokenBucket{tokens: l.burst, lastSeen: now}
		l.buckets[ip] = b
	}
	elapsed := now.Sub(b.lastSeen).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rps)
		b.lastSeen = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}
