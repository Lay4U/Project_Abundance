// SPDX-License-Identifier: Apache-2.0

// Package api is the local HTTP API of DEVELOPMENT.md section 10. It serves one
// node's own state to tools running on the same machine.
//
// Guarantees, each covered by a test in server_test.go:
//   - the listener is refused unless the bind address is a loopback IP literal
//     with an explicit port (so 0.0.0.0, LAN and public addresses never bind);
//   - the Host header must name the bound address or localhost (DNS rebinding);
//   - a request whose Origin header is not this server's own origin is refused;
//   - state-changing (POST) routes also require the local token, which is a
//     random secret stored in the data directory with mode 0600.
//
// Read routes need no token. They return only data that the public event log
// already holds, plus local metrics. Remote peers never reach this server:
// it is not part of the P1 transport.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/metrics"
	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// Defaults and limits for the events route.
const (
	DefaultPageSize = 100
	MaxPageSize     = 500
)

// Config is everything the server needs. Addr must be a loopback IP literal
// with a port, for example "127.0.0.1:7878".
type Config struct {
	Addr    string
	DataDir string
	Index   *store.Index
	Token   string
}

// Server is the HTTP handler behind the local API.
type Server struct {
	cfg     Config
	hosts   map[string]bool
	origins map[string]bool
	mux     *http.ServeMux
}

// ErrNotLoopback is returned when the requested bind address is not loopback.
var ErrNotLoopback = errors.New("api: refusing to bind a non-loopback address")

// CheckLoopbackAddr accepts only "IP:PORT" where IP is a loopback literal and
// PORT is a number greater than zero. Hostnames are refused on purpose: a name
// can resolve to a non-loopback address later.
func CheckLoopbackAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("api: address %q must be IP:PORT: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: %q (use 127.0.0.1 or ::1)", ErrNotLoopback, addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n <= 0 || n > 65535 {
		return fmt.Errorf("api: address %q needs an explicit port between 1 and 65535", addr)
	}
	return nil
}

// New validates cfg and builds the handler. It does not open a socket.
func New(cfg Config) (*Server, error) {
	if err := CheckLoopbackAddr(cfg.Addr); err != nil {
		return nil, err
	}
	if cfg.Index == nil {
		return nil, errors.New("api: an event index is required")
	}
	if len(cfg.Token) < 32 {
		return nil, errors.New("api: a token of at least 32 characters is required")
	}
	_, port, _ := net.SplitHostPort(cfg.Addr)
	s := &Server{
		cfg:     cfg,
		hosts:   map[string]bool{cfg.Addr: true, net.JoinHostPort("localhost", port): true},
		origins: map[string]bool{},
		mux:     http.NewServeMux(),
	}
	for h := range s.hosts {
		s.origins["http://"+h] = true
	}
	s.routes()
	return s, nil
}

// Handler returns the guarded HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /v1/status", s.guard(false, s.status))
	s.mux.HandleFunc("GET /v1/campaigns", s.guard(false, s.campaigns))
	s.mux.HandleFunc("GET /v1/campaigns/{id}/events", s.guard(false, s.events))
	s.mux.HandleFunc("GET /v1/artifacts/{hash}", s.guard(false, s.artifact))
	s.mux.HandleFunc("GET /v1/metrics", s.guard(false, s.metrics))
	s.mux.HandleFunc("POST /v1/contribution/stop", s.guard(true, s.stopContribution))
}

// Serve listens on cfg.Addr and serves until ctx is cancelled.
func Serve(ctx context.Context, cfg Config) error {
	s, err := New(cfg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("api: listening on %s: %w", cfg.Addr, err)
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// guard applies the Host, Origin and (for writes) token checks, then the method.
func (s *Server) guard(write bool, next http.HandlerFunc) http.HandlerFunc {
	method := "GET"
	if write {
		method = "POST"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[r.Host] {
			writeError(w, http.StatusForbidden, "host header is not this server")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !s.origins[o] {
			writeError(w, http.StatusForbidden, "cross-origin request refused")
			return
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if write && !s.tokenOK(r) {
			writeError(w, http.StatusUnauthorized, "missing or wrong local API token")
			return
		}
		next(w, r)
	}
}

func (s *Server) tokenOK(r *http.Request) bool {
	got := r.Header.Get("X-Abundance-Token")
	if got == "" {
		got = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.Token)) == 1
}

type envelope struct {
	OK    bool    `json:"ok"`
	Data  any     `json:"data"`
	Error *string `json:"error"`
}

func writeData(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, envelope{OK: true, Data: data})
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, envelope{OK: false, Error: &msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// allEvents returns every event the local index holds, sorted by event id.
func (s *Server) allEvents(ctx context.Context) ([]*protocol.Event, error) {
	ids, err := s.cfg.Index.HaveIDs(ctx)
	if err != nil {
		return nil, err
	}
	events, err := s.cfg.Index.Events(ctx, ids)
	if err != nil {
		return nil, err
	}
	sort.Slice(events, func(i, j int) bool { return events[i].EventID < events[j].EventID })
	return events, nil
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	events, err := s.allEvents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reading the event index failed")
		return
	}
	consent, err := policy.Load(s.cfg.DataDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reading consent failed")
		return
	}
	campaigns := 0
	for _, e := range events {
		if e.Kind == protocol.KindCampaignCreate {
			campaigns++
		}
	}
	writeData(w, http.StatusOK, map[string]any{
		"api":                  "v1",
		"events":               len(events),
		"campaign_creates":     campaigns,
		"contribution_enabled": consent.ContributionEnabled,
		"daily_api_usd":        consent.DailyAPIUSD,
	})
}

func (s *Server) campaigns(w http.ResponseWriter, r *http.Request) {
	events, err := s.allEvents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reading the event index failed")
		return
	}
	type campaign struct {
		CampaignID string `json:"campaign_id"`
		EventID    string `json:"event_id"`
	}
	out := []campaign{}
	for _, e := range events {
		if e.Kind == protocol.KindCampaignCreate {
			out = append(out, campaign{CampaignID: e.CampaignID, EventID: e.EventID})
		}
	}
	writeData(w, http.StatusOK, out)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit, err := pageLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	after := r.URL.Query().Get("after")
	events, err := s.cfg.Index.EventsByCampaign(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reading the event index failed")
		return
	}
	sort.Slice(events, func(i, j int) bool { return events[i].EventID < events[j].EventID })
	page := []*protocol.Event{}
	for _, e := range events {
		if after != "" && e.EventID <= after {
			continue
		}
		if len(page) == limit {
			break
		}
		page = append(page, e)
	}
	writeData(w, http.StatusOK, map[string]any{"events": page, "limit": limit})
}

func pageLimit(raw string) (int, error) {
	if raw == "" {
		return DefaultPageSize, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > MaxPageSize {
		return 0, fmt.Errorf("limit must be an integer from 1 to %d", MaxPageSize)
	}
	return n, nil
}

func (s *Server) artifact(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !isSHA256Hex(hash) {
		writeError(w, http.StatusBadRequest, "hash must be 64 lowercase hex characters")
		return
	}
	cas := s.cfg.Index.CAS()
	if cas == nil {
		writeError(w, http.StatusNotFound, "no artifact store attached")
		return
	}
	data, err := cas.Get(hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "artifact not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "reading the artifact failed")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	// Acceptance counts only reports from verifiers this node trusts (local consent).
	consent, err := policy.Load(s.cfg.DataDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reading local consent failed")
		return
	}
	d, err := metrics.ComputeWith(r.Context(), s.cfg.Index, metrics.Options{TrustedVerifiers: consent.VerifierOperators()})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "computing metrics failed")
		return
	}
	writeData(w, http.StatusOK, d)
}

func (s *Server) stopContribution(w http.ResponseWriter, r *http.Request) {
	if err := contribute.RequestStop(s.cfg.DataDir); err != nil {
		writeError(w, http.StatusInternalServerError, "writing the stop request failed")
		return
	}
	writeData(w, http.StatusAccepted, map[string]any{"stop_requested": true})
}
