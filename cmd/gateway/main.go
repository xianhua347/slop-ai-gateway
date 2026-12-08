package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/ai"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type tenant struct {
	KeyEnv         string
	ExtraKeyEnvs   []string
	AllowAgentRuns bool
	gateway.Policy
}
type settings struct {
	Tenants      map[string]tenant
	Aliases      map[string]string
	Providers    map[string]providerSetting
	CacheSeconds int
	Agents       []agentConfig
}
type agentConfig struct {
	Name, Model, Instructions string
	MaxSteps                  int
	MCPServers                []string
}
type server struct {
	client      *gateway.Client
	keys        map[[32]byte]string
	flow        *ai.Chain
	agentAccess map[string]bool
	store       *database
}

func newServer(cfg settings, providers map[string]gateway.Provider) (*server, error) {
	return buildServer(cfg, providers, nil)
}
func buildServer(cfg settings, providers map[string]gateway.Provider, store *database) (*server, error) {
	keys := map[[32]byte]string{}
	policies := map[string]gateway.Policy{}
	agentAccess := map[string]bool{}
	for id, t := range cfg.Tenants {
		agentAccess[id] = t.AllowAgentRuns
		for _, env := range append([]string{t.KeyEnv}, t.ExtraKeyEnvs...) {
			if env == "" && store != nil {
				continue
			}
			key := os.Getenv(env)
			if id == "" || key == "" {
				return nil, errors.New("tenant name and bound virtual key required")
			}
			hash := sha256.Sum256([]byte(key))
			if _, ok := keys[hash]; ok {
				return nil, errors.New("duplicate virtual key")
			}
			keys[hash] = id
		}
		if t.BudgetUSD < 0 || t.TokensPerMinute < 0 || t.InputUSDPerMillion < 0 || t.OutputUSDPerMillion < 0 || t.USDPerImage < 0 || t.BudgetUSD > 0 && (t.InputUSDPerMillion <= 0 || t.OutputUSDPerMillion <= 0 || t.USDPerImage <= 0) {
			return nil, errors.New("invalid tenant pricing: budgets require positive rates")
		}
		for _, rate := range t.Prices {
			if rate.InputUSDPerMillion < 0 || rate.OutputUSDPerMillion < 0 || rate.USDPerImage < 0 {
				return nil, errors.New("negative model price")
			}
		}
		policies[id] = t.Policy
	}
	var accounting gateway.Accounting
	if store != nil {
		accounting = store
	}
	c := gateway.New(gateway.Config{Accounting: accounting, Providers: providers, Aliases: cfg.Aliases, Tenants: policies, CacheTTL: time.Duration(cfg.CacheSeconds) * time.Second, Observe: func(o gateway.Observation) {
		if store != nil {
			store.observe(o)
		}
		slog.Info("model call", "tenant", o.TenantID, "request_id", o.RequestID, "agent", o.AgentID, "model", o.Model, "input_tokens", o.Usage.Input, "output_tokens", o.Usage.Output, "estimated_usd", o.EstimatedUSD, "duration", o.Duration, "cached", o.CacheHit, "ok", o.Err == nil)
	}})
	var steps []ai.ChainStep
	for _, spec := range cfg.Agents {
		if spec.Name == "" || spec.Model == "" || spec.MaxSteps < 0 || spec.MaxSteps > 64 {
			return nil, errors.New("invalid agent configuration")
		}
		a := ai.AgentConfig{Name: spec.Name, Model: spec.Model, Instructions: spec.Instructions, MaxSteps: spec.MaxSteps}
		for _, endpoint := range spec.MCPServers {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			tools, err := agent.MCPTools(ctx, endpoint, nil)
			cancel()
			if err != nil {
				return nil, fmt.Errorf("load tools for %s: %w", spec.Name, err)
			}
			a.Tools = append(a.Tools, tools...)
		}
		// Persisted console configurations historically use one model call by default.
		if a.MaxSteps == 0 {
			a.MaxSteps = 1
		}
		steps = append(steps, a)
	}
	var flow *ai.Chain
	if len(steps) > 0 {
		var memory agent.Memory = &agent.LocalMemory{}
		if store != nil {
			memory = store
		}
		var err error
		flow, err = ai.NewChain(ai.ChainConfig{Steps: steps, Memory: memory, OnEvent: logAgentEvent})
		if err != nil {
			return nil, err
		}
	}
	return &server{c, keys, flow, agentAccess, store}, nil
}
func logAgentEvent(ctx context.Context, e agent.Event) {
	switch e.Type {
	case "agent_start", "agent_end", "agent_error", "tool_call", "tool_result":
		m := gateway.MetadataFrom(ctx)
		slog.Info("agent event", "type", e.Type, "agent", e.Agent, "tenant", m.TenantID, "request_id", m.RequestID)
	}
}
func fail(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	switch {
	case errors.Is(err, gateway.ErrDenied):
		code = 403
	case errors.Is(err, gateway.ErrLimit):
		code = 429
	case errors.Is(err, gateway.ErrInvalid), errors.Is(err, gateway.ErrCapability):
		code = 400
	case errors.Is(err, agent.ErrConflict):
		code = 409
	}
	http.Error(w, http.StatusText(code), code)
}
func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON request", 400)
		return false
	}
	return true
}
func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"status": "ok"}) })
	api := http.NewServeMux()
	mux.Handle("/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		digest := sha256.Sum256([]byte(key))
		tenant, found := s.keys[digest]
		if ok && !found && s.store != nil {
			var err error
			tenant, err = s.store.lookupKey(digest)
			found = err == nil
		}
		if !ok || !found {
			http.Error(w, "invalid virtual key", 401)
			return
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			http.Error(w, "request ID unavailable", 500)
			return
		}
		rid := hex.EncodeToString(id[:])
		w.Header().Set("X-Request-ID", rid)
		ctx := gateway.WithMetadata(gateway.WithClient(r.Context(), s.client), gateway.Metadata{TenantID: tenant, RequestID: rid})
		api.ServeHTTP(w, r.WithContext(ctx))
	}))
	text := func(live bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req gateway.TextRequest
			if !decode(w, r, &req) {
				return
			}
			for k := range req.ProviderOptions {
				switch k {
				case "temperature", "top_p", "topP", "thinking", "thinkingConfig", "enable_thinking", "reasoning":
				default:
					http.Error(w, "provider option unavailable on HTTP API", 400)
					return
				}
			}
			if live || req.Stream {
				events(w, gateway.StreamText(r.Context(), req).Events())
				return
			}
			res, err := gateway.GenerateText(r.Context(), req)
			if err != nil {
				fail(w, err)
				return
			}
			reply(w, res)
		}
	}
	api.HandleFunc("POST /v1/text", text(false))
	api.HandleFunc("POST /v1/text/stream", text(true))
	api.HandleFunc("POST /v1/images", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			gateway.ImageRequest
			Stream bool `json:"stream"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Stream {
			events(w, gateway.StreamImage(r.Context(), req.ImageRequest))
			return
		}
		imgs, err := gateway.GenerateImage(r.Context(), req.ImageRequest)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, imgs)
	})
	api.HandleFunc("POST /v1/agents/run", func(w http.ResponseWriter, r *http.Request) {
		if !s.agentAccess[gateway.MetadataFrom(r.Context()).TenantID] {
			fail(w, gateway.ErrDenied)
			return
		}
		var req struct {
			Session, Prompt string
			Stream          *bool `json:"stream"`
		}
		if !decode(w, r, &req) {
			return
		}
		if s.flow == nil || req.Prompt == "" {
			http.Error(w, "configured agents and a prompt required", 400)
			return
		}
		if req.Stream == nil || *req.Stream {
			events(w, s.flow.StreamSession(r.Context(), req.Session, req.Prompt))
			return
		}
		result, err := s.flow.RunSession(r.Context(), req.Session, req.Prompt)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, result)
	})
	return mux
}
func events[T any](w http.ResponseWriter, seq func(func(T, error) bool)) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	sent := false
	rc := http.NewResponseController(w)
	seq(func(e T, err error) bool {
		if err != nil {
			if !sent {
				fail(w, err)
			} else {
				fmt.Fprint(w, "event: error\ndata: {\"error\":\"stream failed\"}\n\n")
				_ = rc.Flush()
			}
			return false
		}
		b, err := json.Marshal(e)
		if err != nil {
			return false
		}
		sent = true
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		return rc.Flush() == nil
	})
}
func run() error {
	var cfg settings
	if path := os.Getenv("GATEWAY_CONFIG"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &cfg); err != nil {
			return err
		}
	}
	dir := os.Getenv("GATEWAY_DATA")
	if dir == "" {
		dir = "data"
	}
	app, err := openConsole(dir, cfg)
	if err != nil {
		return err
	}
	defer app.db.Close()
	addr := os.Getenv("GATEWAY_ADDR")
	if addr == "" {
		addr = "127.0.0.1:3000"
	}
	srv := &http.Server{Addr: addr, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	shutdown := make(chan error, 1)
	go func() {
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdown <- srv.Shutdown(timeout)
	}()
	slog.Info("gateway listening", "addr", addr)
	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return <-shutdown
	}
	return err
}
func main() {
	if err := run(); err != nil {
		slog.Error("gateway stopped", "error", err)
		os.Exit(1)
	}
}
