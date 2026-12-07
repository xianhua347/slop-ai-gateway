package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type providerSetting struct {
	Disabled bool
	Sealed   string `json:",omitempty"`
}
type console struct {
	db       *database
	mu       sync.Mutex
	cfg      settings
	revision int64
	admin    string
	vault    cipher.AEAD
	live     atomic.Pointer[runtimeState]
}
type runtimeState struct {
	server  *server
	handler http.Handler
}

func openConsole(dir string, seed settings) (*console, error) {
	db, err := openDatabase(dir)
	if err != nil {
		return nil, err
	}
	a := &console{db: db}
	if err = a.init(dir, seed); err != nil {
		db.Close()
		return nil, err
	}
	return a, nil
}
func (a *console) init(dir string, seed settings) error {
	var err error
	a.admin = os.Getenv("GATEWAY_ADMIN_TOKEN")
	if a.admin == "" {
		a.admin, err = localSecret(filepath.Join(dir, "admin.token"))
		if err != nil {
			return err
		}
	}
	if len(a.admin) < 24 {
		return errors.New("administrator token must have at least 24 characters")
	}
	master, err := localSecret(filepath.Join(dir, "vault.key"))
	if err != nil {
		return err
	}
	key, err := hex.DecodeString(master)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	a.vault, err = cipher.NewGCM(block)
	if err != nil {
		return err
	}
	var b []byte
	err = a.db.QueryRow("SELECT revision,body FROM configuration WHERE id=1").Scan(&a.revision, &b)
	if errors.Is(err, sql.ErrNoRows) {
		if seed.Aliases == nil {
			seed.Aliases = map[string]string{"default": "openai/gpt-4.1", "fast": "gemini/gemini-2.5-flash", "image": "openai/gpt-image-1"}
		}
		if seed.Tenants == nil {
			seed.Tenants = map[string]tenant{}
		}
		if seed.Providers == nil {
			seed.Providers = map[string]providerSetting{}
		}
		b, err = json.Marshal(seed)
		if err != nil {
			return err
		}
		if _, err = a.db.Exec("INSERT INTO configuration VALUES(1,1,?)", b); err != nil {
			return err
		}
		a.revision = 1
	} else if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &a.cfg); err != nil {
		return err
	}
	rt, err := a.prepare(a.cfg)
	if err == nil {
		a.live.Store(rt)
	}
	return err
}
func (a *console) prepare(cfg settings) (*runtimeState, error) {
	providers := gateway.EnvironmentProviders()
	for name, opt := range cfg.Providers {
		p, ok := providers[name].(*gateway.HTTPProvider)
		if !ok {
			return nil, errors.New("unknown provider")
		}
		if opt.Disabled {
			delete(providers, name)
			continue
		}
		if opt.Sealed != "" {
			b, err := base64.StdEncoding.DecodeString(opt.Sealed)
			if err != nil || len(b) < a.vault.NonceSize() {
				return nil, errors.New("invalid sealed credential")
			}
			key, err := a.vault.Open(nil, b[:a.vault.NonceSize()], b[a.vault.NonceSize():], []byte(name))
			if err != nil {
				return nil, errors.New("credential decryption failed")
			}
			p.Key = string(key)
		}
	}
	s, err := buildServer(cfg, providers, a.db)
	if err != nil {
		return nil, err
	}
	return &runtimeState{s, s.routes()}, nil
}
func (a *console) sign(value string) string {
	mac := hmac.New(sha256.New, []byte(a.admin))
	mac.Write([]byte("session:" + value))
	return hex.EncodeToString(mac.Sum(nil))
}
func (a *console) authed(r *http.Request) bool {
	if h := r.Header.Get("Authorization"); h != "" {
		return subtle.ConstantTimeCompare([]byte(h), []byte("Bearer "+a.admin)) == 1
	}
	c, err := r.Cookie("slop_session")
	if err != nil {
		return false
	}
	exp, sig, ok := strings.Cut(c.Value, ".")
	ts, err := strconv.ParseInt(exp, 10, 64)
	return ok && err == nil && ts > time.Now().Unix() && hmac.Equal([]byte(sig), []byte(a.sign(exp)))
}
func (a *console) routes() http.Handler {
	root := http.NewServeMux()
	api := http.NewServeMux()
	root.Handle("/admin/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" && r.Header.Get("X-Slop-Admin") != "1" {
			http.Error(w, "missing administration header", 403)
			return
		}
		if !(r.Method == "POST" && r.URL.Path == "/admin/api/session") && !a.authed(r) {
			http.Error(w, "administrator login required", 401)
			return
		}
		api.ServeHTTP(w, r)
	}))
	api.HandleFunc("POST /admin/api/session", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Token string }
		if !decode(w, r, &v) {
			return
		}
		if subtle.ConstantTimeCompare([]byte(v.Token), []byte(a.admin)) != 1 {
			http.Error(w, "管理令牌无效", 401)
			return
		}
		exp := strconv.FormatInt(time.Now().Add(8*time.Hour).Unix(), 10)
		http.SetCookie(w, &http.Cookie{Name: "slop_session", Value: exp + "." + a.sign(exp), Path: "/admin/api/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: 28800})
		w.WriteHeader(204)
	})
	api.HandleFunc("DELETE /admin/api/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "slop_session", Path: "/admin/api/", HttpOnly: true, MaxAge: -1})
		w.WriteHeader(204)
	})
	api.HandleFunc("GET /admin/api/config", a.getConfig)
	api.HandleFunc("POST /admin/api/config", a.changeConfig)
	api.HandleFunc("POST /admin/api/keys", a.createKey)
	api.HandleFunc("DELETE /admin/api/keys/{id}", a.revokeKey)
	api.HandleFunc("POST /admin/api/cache/clear", func(w http.ResponseWriter, r *http.Request) {
		a.live.Load().server.client.ClearCache()
		w.WriteHeader(204)
	})
	api.HandleFunc("GET /admin/api/overview", a.overview)
	api.HandleFunc("GET /admin/api/logs", a.logs)
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.live.Load().handler.ServeHTTP(w, r) })
	root.Handle("/v1/", serve)
	root.Handle("/healthz", serve)
	dir := os.Getenv("GATEWAY_WEB_DIR")
	if dir == "" {
		dir = "web/dist"
	}
	root.Handle("GET /assets/", http.FileServer(http.Dir(dir)))
	root.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, filepath.Join(dir, "index.html")) })
	return root
}

type keyInfo struct {
	ID, Tenant, Name string
	Created          int64
}

func (a *console) getConfig(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rows, err := a.db.Query("SELECT id,tenant,name,created FROM virtual_keys ORDER BY created DESC,id")
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	keys := []keyInfo{}
	for rows.Next() {
		var k keyInfo
		if err = rows.Scan(&k.ID, &k.Tenant, &k.Name, &k.Created); err != nil {
			fail(w, err)
			return
		}
		keys = append(keys, k)
	}
	if err = rows.Err(); err != nil {
		fail(w, err)
		return
	}
	spend := map[string]float64{}
	usageRows, err := a.db.Query("SELECT tenant,cost FROM ledger")
	if err != nil {
		fail(w, err)
		return
	}
	defer usageRows.Close()
	for usageRows.Next() {
		var id string
		var amount float64
		if err := usageRows.Scan(&id, &amount); err != nil {
			fail(w, err)
			return
		}
		spend[id] = amount
	}
	if err := usageRows.Err(); err != nil {
		fail(w, err)
		return
	}
	ps := map[string]any{}
	for name, provider := range gateway.EnvironmentProviders() {
		opt := a.cfg.Providers[name]
		ps[name] = map[string]bool{"Disabled": opt.Disabled, "Configured": opt.Sealed != "" || provider.(*gateway.HTTPProvider).Key != ""}
	}
	reply(w, map[string]any{"Revision": a.revision, "Tenants": a.cfg.Tenants, "Aliases": a.cfg.Aliases, "Agents": a.cfg.Agents, "CacheSeconds": a.cfg.CacheSeconds, "Providers": ps, "Keys": keys, "Spend": spend})
}

type edit struct {
	Revision int64
	Kind, ID string
	Remove   bool
	Value    json.RawMessage
}

func (a *console) changeConfig(w http.ResponseWriter, r *http.Request) {
	var e edit
	if !decode(w, r, &e) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if e.Revision != a.revision {
		http.Error(w, "配置已更新，请刷新后重试", 409)
		return
	}
	b, err := json.Marshal(a.cfg)
	if err != nil {
		fail(w, err)
		return
	}
	var next settings
	if err = json.Unmarshal(b, &next); err != nil {
		fail(w, err)
		return
	}
	if err = a.edit(&next, e); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	rt, err := a.prepare(next)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	b, err = json.Marshal(next)
	if err != nil {
		fail(w, err)
		return
	}
	res, err := a.db.Exec("UPDATE configuration SET revision=revision+1,body=? WHERE id=1 AND revision=?", b, e.Revision)
	if err != nil {
		fail(w, err)
		return
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		http.Error(w, "configuration conflict", 409)
		return
	}
	a.cfg = next
	a.revision++
	a.live.Store(rt)
	w.WriteHeader(204)
}
func (a *console) edit(c *settings, e edit) error {
	if len(e.ID) > 128 {
		return errors.New("identifier too long")
	}
	switch e.Kind {
	case "alias":
		if e.ID == "" || strings.Contains(e.ID, "/") {
			return errors.New("invalid alias")
		}
		if e.Remove {
			delete(c.Aliases, e.ID)
			return nil
		}
		var target string
		if err := json.Unmarshal(e.Value, &target); err != nil {
			return err
		}
		prefix, model, ok := strings.Cut(target, "/")
		if !ok || model == "" || gateway.EnvironmentProviders()[prefix] == nil {
			return errors.New("目标格式为 provider/model")
		}
		c.Aliases[e.ID] = target
	case "provider":
		if gateway.EnvironmentProviders()[e.ID] == nil {
			return errors.New("unknown provider")
		}
		var v struct {
			Disabled, ClearKey bool
			Key                string
		}
		if err := json.Unmarshal(e.Value, &v); err != nil {
			return err
		}
		opt := c.Providers[e.ID]
		opt.Disabled = v.Disabled
		if v.ClearKey {
			opt.Sealed = ""
		}
		if v.Key != "" {
			nonce := make([]byte, a.vault.NonceSize())
			if _, err := rand.Read(nonce); err != nil {
				return err
			}
			opt.Sealed = base64.StdEncoding.EncodeToString(a.vault.Seal(nonce, nonce, []byte(v.Key), []byte(e.ID)))
		}
		c.Providers[e.ID] = opt
	case "tenant":
		if strings.TrimSpace(e.ID) == "" {
			return errors.New("tenant ID required")
		}
		var v struct {
			Models                                                          []string
			TokensPerMinute                                                 int
			BudgetUSD, InputUSDPerMillion, OutputUSDPerMillion, USDPerImage float64
			AllowAgentRuns                                                  bool
		}
		if err := json.Unmarshal(e.Value, &v); err != nil {
			return err
		}
		t := c.Tenants[e.ID]
		t.Models = v.Models
		t.TokensPerMinute = v.TokensPerMinute
		t.BudgetUSD = v.BudgetUSD
		t.InputUSDPerMillion = v.InputUSDPerMillion
		t.OutputUSDPerMillion = v.OutputUSDPerMillion
		t.USDPerImage = v.USDPerImage
		t.AllowAgentRuns = v.AllowAgentRuns
		c.Tenants[e.ID] = t
	case "cache":
		if err := json.Unmarshal(e.Value, &c.CacheSeconds); err != nil {
			return err
		}
		if c.CacheSeconds < 0 || c.CacheSeconds > 86400 {
			return errors.New("TTL must be in [0,86400]")
		}
	case "agents":
		if err := json.Unmarshal(e.Value, &c.Agents); err != nil {
			return err
		}
		if len(c.Agents) > 32 {
			return errors.New("最多支持 32 个 Agent")
		}
	default:
		return errors.New("unknown configuration operation")
	}
	return nil
}
func (a *console) createKey(w http.ResponseWriter, r *http.Request) {
	var v struct{ Tenant, Name string }
	if !decode(w, r, &v) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.cfg.Tenants[v.Tenant]; !ok || strings.TrimSpace(v.Name) == "" {
		http.Error(w, "租户和密钥名称为必填项", 400)
		return
	}
	token, err := randomToken()
	if err != nil {
		fail(w, err)
		return
	}
	token = "sk-virtual-" + token
	digest := sha256.Sum256([]byte(token))
	id := hex.EncodeToString(digest[:8])
	_, err = a.db.Exec("INSERT INTO virtual_keys VALUES(?,?,?,?,?)", id, v.Tenant, v.Name, digest[:], time.Now().Unix())
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]string{"Key": token, "ID": id})
}
func (a *console) revokeKey(w http.ResponseWriter, r *http.Request) {
	res, err := a.db.Exec("DELETE FROM virtual_keys WHERE id=?", r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		fail(w, err)
		return
	}
	if n == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(204)
}
