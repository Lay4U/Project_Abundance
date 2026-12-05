// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/store"
)

const testAddr = "127.0.0.1:7878"

func newTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	dir := t.TempDir()
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	token, err := LoadOrCreateToken(filepath.Join(dir, TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Addr: testAddr, DataDir: dir, Index: ix, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	return s, dir, token
}

func do(t *testing.T, s *Server, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://"+testAddr+target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestNonLoopbackBindIsRefused(t *testing.T) {
	refused := []string{
		"0.0.0.0:7878",
		"[::]:7878",
		"192.168.1.10:7878",
		"203.0.113.7:7878",
		":7878",
		"localhost:7878",
		"example.com:7878",
		"127.0.0.1",
		"127.0.0.1:0",
	}
	for _, addr := range refused {
		if err := CheckLoopbackAddr(addr); err == nil {
			t.Errorf("CheckLoopbackAddr(%q) accepted a non-loopback or malformed bind", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:7878", "[::1]:7878"} {
		if err := CheckLoopbackAddr(addr); err != nil {
			t.Errorf("CheckLoopbackAddr(%q) refused a loopback bind: %v", addr, err)
		}
	}
}

func TestServeRefusesNonLoopbackWithoutListening(t *testing.T) {
	err := Serve(context.Background(), Config{Addr: "0.0.0.0:7878", Token: strings.Repeat("a", 32)})
	if err == nil {
		t.Fatal("Serve accepted 0.0.0.0")
	}
}

func TestStateChangingRouteRequiresLocalToken(t *testing.T) {
	s, dir, token := newTestServer(t)
	stop := filepath.Join(dir, "contribute.stop")

	if rec := do(t, s, "POST", "/v1/contribution/stop", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d, want 401", rec.Code)
	}
	if rec := do(t, s, "POST", "/v1/contribution/stop", map[string]string{
		"Authorization": "Bearer " + strings.Repeat("b", 64),
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: got %d, want 401", rec.Code)
	}
	if _, err := os.Stat(stop); err == nil {
		t.Fatal("a refused request wrote the stop file")
	}
	rec := do(t, s, "POST", "/v1/contribution/stop", map[string]string{"X-Abundance-Token": token})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("right token: got %d, want 202 (body %s)", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(stop); err != nil {
		t.Fatalf("accepted stop did not write the stop file: %v", err)
	}
}

func TestForeignOriginIsRejectedAndSameOriginAccepted(t *testing.T) {
	s, _, token := newTestServer(t)
	auth := map[string]string{"Authorization": "Bearer " + token}

	foreign := map[string]string{
		"Origin":        "https://evil.example",
		"Authorization": "Bearer " + token,
	}
	if rec := do(t, s, "POST", "/v1/contribution/stop", foreign); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin on write: got %d, want 403", rec.Code)
	}
	if rec := do(t, s, "GET", "/v1/status", map[string]string{"Origin": "http://evil.example"}); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin on read: got %d, want 403", rec.Code)
	}
	same := map[string]string{"Origin": "http://" + testAddr, "Authorization": "Bearer " + token}
	if rec := do(t, s, "POST", "/v1/contribution/stop", same); rec.Code != http.StatusAccepted {
		t.Fatalf("same origin with token: got %d, want 202", rec.Code)
	}
	if rec := do(t, s, "GET", "/v1/status", auth); rec.Code != http.StatusOK {
		t.Fatalf("status with token: got %d, want 200", rec.Code)
	}
}

func TestForeignHostHeaderIsRejected(t *testing.T) {
	s, _, _ := newTestServer(t)
	req := httptest.NewRequest("GET", "http://"+testAddr+"/v1/status", nil)
	req.Host = "attacker.example:7878"
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign Host: got %d, want 403 (DNS rebinding guard)", rec.Code)
	}
}

func TestWriteRouteRefusesGetAndReadRoutesRefusePost(t *testing.T) {
	s, _, token := newTestServer(t)
	if rec := do(t, s, "GET", "/v1/contribution/stop", map[string]string{"Authorization": "Bearer " + token}); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET on write route: got %d, want 405", rec.Code)
	}
	if rec := do(t, s, "POST", "/v1/status", map[string]string{"Authorization": "Bearer " + token}); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST on read route: got %d, want 405", rec.Code)
	}
}

func TestMetricsUnmeasuredValuesAreNullNotZero(t *testing.T) {
	s, _, _ := newTestServer(t)
	rec := do(t, s, "GET", "/v1/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics: got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, field := range []string{
		"reproducibility_rate", "median_reproduction_seconds", "known_api_cost_usd",
		"measured_energy_wh", "energy_measurement_coverage", "replica_availability",
		"mandatory_founder_cost_usd",
	} {
		if !strings.Contains(body, `"`+field+`":null`) {
			t.Errorf("field %s is not null on an empty index: %s", field, body)
		}
	}
	for _, field := range []string{"attempts_total", "failed_attempts", "accepted_unique_results"} {
		if !strings.Contains(body, `"`+field+`":0`) {
			t.Errorf("observed count %s should be 0 on an empty index: %s", field, body)
		}
	}
}

func TestEventsRejectsBadLimitAndArtifactRejectsBadHash(t *testing.T) {
	s, _, _ := newTestServer(t)
	if rec := do(t, s, "GET", "/v1/campaigns/c1/events?limit=0", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit 0: got %d, want 400", rec.Code)
	}
	if rec := do(t, s, "GET", "/v1/artifacts/../../etc", nil); rec.Code == http.StatusOK {
		t.Fatal("path traversal artifact request succeeded")
	}
	if rec := do(t, s, "GET", "/v1/artifacts/"+strings.Repeat("A", 64), nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("uppercase hash: got %d, want 400", rec.Code)
	}
	if rec := do(t, s, "GET", "/v1/artifacts/"+strings.Repeat("a", 64), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("absent artifact: got %d, want 404", rec.Code)
	}
}

func TestLoadOrCreateTokenIsStableAndLongEnough(t *testing.T) {
	path := filepath.Join(t.TempDir(), TokenFileName)
	first, err := LoadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if first != second || len(first) != 64 {
		t.Fatalf("token not stable or wrong length: %q vs %q", first, second)
	}
}
