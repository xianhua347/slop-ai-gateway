package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersistentAdministration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GATEWAY_ADMIN_TOKEN", "test-administrator-token-32-bytes")
	a, err := openConsole(dir, settings{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Slop-Admin", "1")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, r)
		return w
	}
	admin := os.Getenv("GATEWAY_ADMIN_TOKEN")
	if call("GET", "/admin/api/config", "", "").Code != 401 {
		t.Fatal("unprotected config")
	}
	login := call("POST", "/admin/api/session", `{"Token":"test-administrator-token-32-bytes"}`, "")
	if login.Code != 204 || !login.Result().Cookies()[0].HttpOnly {
		t.Fatal("login failed")
	}
	change := func(kind, id string, value any) {
		b, _ := json.Marshal(map[string]any{"Revision": a.revision, "Kind": kind, "ID": id, "Value": value})
		w := call("POST", "/admin/api/config", string(b), admin)
		if w.Code != 204 {
			t.Fatalf("change: %s", w.Body.String())
		}
	}
	change("tenant", "demo", map[string]any{"Models": []string{"openai/allowed"}, "AllowAgentRuns": true})
	change("alias", "demo-model", "openai/allowed")
	change("cache", "", 30)
	change("provider", "openai", map[string]any{"Key": "provider-test-value"})
	change("agents", "", []agentConfig{{Name: "writer", Model: "demo-model"}})
	w := call("POST", "/admin/api/keys", `{"Tenant":"demo","Name":"sample"}`, admin)
	var key struct{ ID, Key string }
	if json.Unmarshal(w.Body.Bytes(), &key) != nil || key.Key == "" {
		t.Fatal("key creation")
	}
	if w = call("GET", "/admin/api/config", "", admin); strings.Contains(w.Body.String(), key.Key) || strings.Contains(w.Body.String(), "provider-test-value") {
		t.Fatal("credential disclosure")
	}
	var stored string
	a.db.QueryRow("SELECT body FROM configuration").Scan(&stored)
	if strings.Contains(stored, "provider-test-value") {
		t.Fatal("plaintext credential persisted")
	}
	stale := call("POST", "/admin/api/config", `{"Revision":1,"Kind":"cache","Value":50}`, admin)
	if stale.Code != 409 {
		t.Fatal("stale config accepted")
	}
	state := agent.Session{Tenant: "demo", ID: "one"}
	ctx := context.Background()
	if err := a.db.Save(ctx, state, 0, []gateway.Message{{Role: "user", Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.db.Save(ctx, state, 0, nil), agent.ErrConflict) {
		t.Fatal("lost update")
	}
	p := gateway.Policy{BudgetUSD: 1, OutputUSDPerMillion: 100000}
	finish, err := a.db.Reserve("demo", p, gateway.Usage{Output: 10}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = finish(gateway.Usage{Output: 5}, 0); err != nil {
		t.Fatal(err)
	}
	a.db.observe(gateway.Observation{Metadata: gateway.Metadata{TenantID: "demo", RequestID: "r1"}, Model: "demo-model", Usage: gateway.Usage{Input: 2, Output: 3}})
	a.db.Close()
	a, err = openConsole(dir, settings{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if a.cfg.CacheSeconds != 30 || len(a.cfg.Agents) != 1 || a.cfg.Aliases["demo-model"] != "openai/allowed" {
		t.Fatal("configuration lost")
	}
	if _, err = a.db.Reserve("demo", p, gateway.Usage{Output: 6}, 0); !errors.Is(err, gateway.ErrLimit) {
		t.Fatal("budget lost")
	}
	st, err := a.db.Load(ctx, state)
	if err != nil || st.Version != 1 || len(st.Messages) != 1 {
		t.Fatal(st, err)
	}
	if w := call("GET", "/admin/api/overview", "", admin); !strings.Contains(w.Body.String(), `"Tokens":5`) {
		t.Fatal(w.Body.String())
	}
	if w := call("GET", "/admin/api/logs?q=demo", "", admin); !strings.Contains(w.Body.String(), `"Request":"r1"`) {
		t.Fatal(w.Body.String())
	}
	if tenant, err := a.db.lookupKey(sha256.Sum256([]byte(key.Key))); err != nil || tenant != "demo" {
		t.Fatal(err)
	}
	if call("POST", "/v1/text", `{"model":"openai/other","prompt":"hi"}`, key.Key).Code != 403 {
		t.Fatal("scope check")
	}
	if w := call("DELETE", "/admin/api/keys/"+key.ID, "", admin); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if call("POST", "/v1/text", "{}", key.Key).Code != 401 {
		t.Fatal("revocation ineffective")
	}
	if _, err := os.Stat(filepath.Join(dir, "gateway.sqlite")); err != nil {
		t.Fatal(err)
	}
}
func TestMutationRequiresAdminHeader(t *testing.T) {
	a, err := openConsole(t.TempDir(), settings{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	r := httptest.NewRequest(http.MethodPost, "/admin/api/cache/clear", nil)
	r.Header.Set("Authorization", "Bearer "+a.admin)
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
