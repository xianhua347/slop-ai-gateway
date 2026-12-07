package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Provider interface {
	Text(context.Context, TextRequest, bool, func(Event) error) error
	Image(context.Context, ImageRequest) ([]Image, error)
}
type Price struct{ InputUSDPerMillion, OutputUSDPerMillion, USDPerImage float64 }
type Policy struct {
	Prices                                               map[string]Price
	Models                                               []string
	TokensPerMinute                                      int
	BudgetUSD                                            float64
	InputUSDPerMillion, OutputUSDPerMillion, USDPerImage float64
}
type Observation struct {
	Metadata
	Model        string
	Duration     time.Duration
	Usage        Usage
	EstimatedUSD float64
	CacheHit     bool
	Err          error
}
type Accounting interface {
	Reserve(tenant string, policy Policy, usage Usage, images int) (func(Usage, int) error, error)
}
type Config struct {
	Accounting Accounting
	Providers  map[string]Provider
	Aliases    map[string]string
	Tenants    map[string]Policy
	CacheTTL   time.Duration
	Observe    func(Observation)
}
type ledger struct {
	minute int64
	tokens int
	cost   float64
}
type entry struct {
	events []Event
	until  time.Time
}
type Client struct {
	cfg     Config
	mu      sync.Mutex
	ledgers map[string]*ledger
	cache   map[[32]byte]entry
}

func New(cfg Config) *Client {
	return &Client{cfg: cfg, ledgers: map[string]*ledger{}, cache: map[[32]byte]entry{}}
}

var ErrDenied = errors.New("model access denied")
var ErrLimit = errors.New("tenant quota exceeded")
var ErrInvalid = errors.New("invalid request")
var ErrStepLimit = errors.New("tool step limit reached")

func (c *Client) route(ctx context.Context, model string) (Provider, string, Policy, error) {
	if alias, ok := c.cfg.Aliases[model]; ok {
		model = alias
	}
	prefix, id, ok := strings.Cut(model, "/")
	p := c.cfg.Providers[prefix]
	if !ok || id == "" || p == nil {
		return nil, "", Policy{}, fmt.Errorf("%w: unknown model route", ErrInvalid)
	}
	var policy Policy
	if c.cfg.Tenants != nil {
		var found bool
		policy, found = c.cfg.Tenants[MetadataFrom(ctx).TenantID]
		allowed := false
		for _, m := range policy.Models {
			if m == "*" || m == model {
				allowed = true
				break
			}
		}
		if price, ok := policy.Prices[model]; ok {
			policy.InputUSDPerMillion = price.InputUSDPerMillion
			policy.OutputUSDPerMillion = price.OutputUSDPerMillion
			policy.USDPerImage = price.USDPerImage
		}
		if !found || !allowed {
			return nil, "", policy, ErrDenied
		}
	}
	return p, id, policy, nil
}
func EstimatedCost(p Policy, u Usage, images int) float64 {
	return (float64(u.Input)*p.InputUSDPerMillion+float64(u.Output)*p.OutputUSDPerMillion)/1e6 + float64(images)*p.USDPerImage
}
func (c *Client) reserve(id string, p Policy, u Usage, images int) (func(Usage, int) error, error) {
	if c.cfg.Accounting != nil {
		return c.cfg.Accounting.Reserve(id, p, u, images)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.ledgers[id]
	if l == nil {
		l = &ledger{}
		c.ledgers[id] = l
	}
	minute := time.Now().Unix() / 60
	if minute != l.minute {
		l.minute = minute
		l.tokens = 0
	}
	n := u.Input + u.Output
	amount := EstimatedCost(p, u, images)
	if p.TokensPerMinute > 0 && l.tokens+n > p.TokensPerMinute || p.BudgetUSD > 0 && l.cost+amount > p.BudgetUSD {
		return nil, ErrLimit
	}
	l.tokens += n
	l.cost += amount
	return func(actual Usage, imgs int) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if minute == l.minute {
			l.tokens += actual.Input + actual.Output - n
		}
		l.cost = math.Max(0, l.cost+EstimatedCost(p, actual, imgs)-amount)
		return nil
	}, nil
}
func (c *Client) notify(o Observation, start time.Time, err error) {
	if c.cfg.Observe != nil {
		o.Duration = time.Since(start)
		o.Err = err
		c.cfg.Observe(o)
	}
}
func (c *Client) stream(ctx context.Context, request TextRequest, live bool) Stream {
	var consumed atomic.Bool
	return Stream{func(y func(Event, error) bool) {
		if consumed.Swap(true) {
			y(Event{}, errors.New("stream already consumed"))
			return
		}
		r := request
		r.Messages = append([]Message(nil), request.Messages...)
		if r.Prompt != "" {
			r.Messages = append(r.Messages, Message{Role: "user", Content: r.Prompt})
			r.Prompt = ""
		}
		if len(r.Messages) == 0 || r.MaxSteps < 0 || r.MaxSteps > 64 || r.MaxTokens < 0 || r.MaxTokens > 1<<20 {
			y(Event{}, ErrInvalid)
			return
		}
		if r.MaxTokens == 0 {
			r.MaxTokens = 1024
		}
		if r.MaxSteps == 0 {
			r.MaxSteps = 1
		}
		handlers := map[string]Tool{}
		for _, t := range r.Tools {
			if t.Name == "" || handlers[t.Name].Run != nil || t.Run == nil {
				y(Event{}, ErrInvalid)
				return
			}
			handlers[t.Name] = t
		}
		p, id, policy, err := c.route(ctx, r.Model)
		if err != nil {
			y(Event{}, err)
			return
		}
		route := r.Model
		r.Model = id
		for step := 0; step < r.MaxSteps; step++ {
			if err := ctx.Err(); err != nil {
				y(Event{}, err)
				return
			}
			if step > 0 && !y(Event{Type: "step_start"}, nil) {
				return
			}
			var calls []Call
			var body strings.Builder
			err = c.step(ctx, p, r, route, live, policy, func(e Event) error {
				if !y(e, nil) {
					return errStop
				}
				switch e.Type {
				case "text":
					body.WriteString(e.Text)
				case "tool_call":
					calls = append(calls, *e.Call)
				}
				return nil
			})
			if err != nil {
				if !errors.Is(err, errStop) {
					y(Event{}, err)
				}
				return
			}
			if len(calls) == 0 || r.MaxSteps == 1 {
				return
			}
			if step+1 == r.MaxSteps {
				y(Event{}, ErrStepLimit)
				return
			}
			r.Messages = append(r.Messages, Message{Role: "assistant", Content: body.String(), Calls: calls})
			for _, call := range calls {
				t, ok := handlers[call.Name]
				if !ok {
					y(Event{}, fmt.Errorf("unknown tool %q", call.Name))
					return
				}
				v, err := t.Run(ctx, json.RawMessage(call.Arguments))
				if err != nil {
					y(Event{}, err)
					return
				}
				b, err := json.Marshal(v)
				if err != nil {
					y(Event{}, err)
					return
				}
				r.Messages = append(r.Messages, Message{Role: "tool", Name: t.Name, CallID: call.ID, Content: string(b)})
				if !y(Event{Type: "tool_result", Call: &call, Text: string(b)}, nil) {
					return
				}
			}
		}
	}}
}

var errStop = errors.New("consumer stopped")

func (c *Client) step(ctx context.Context, p Provider, r TextRequest, route string, live bool, policy Policy, emit func(Event) error) (err error) {
	o := Observation{Metadata: MetadataFrom(ctx), Model: route}
	start := time.Now()
	defer func() { c.notify(o, start, err) }()
	envelope := []any{o.TenantID, route, r, r.Schema}
	for _, t := range r.Tools {
		envelope = append(envelope, t.Name, t.Description, t.Parameters)
	}
	b, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	key := sha256.Sum256(b)
	cacheable := c.cfg.CacheTTL > 0 && !live && len(r.Tools) == 0 && len(r.ProviderOptions) == 0
	if cacheable {
		c.mu.Lock()
		e := c.cache[key]
		c.mu.Unlock()
		if time.Now().Before(e.until) {
			o.CacheHit = true
			for _, event := range e.events {
				if err := emit(event); err != nil {
					return err
				}
			}
			return nil
		}
	}
	estimate := Usage{Input: len(b), Output: r.MaxTokens}
	finish, err := c.reserve(o.TenantID, policy, estimate, 0)
	if err != nil {
		return err
	}
	actual := estimate
	defer func() { err = errors.Join(err, finish(actual, 0)); o.EstimatedUSD = EstimatedCost(policy, actual, 0) }()
	var events []Event
	err = p.Text(ctx, r, live, func(e Event) error {
		if e.Usage != nil {
			o.Usage = *e.Usage
			actual = *e.Usage
		}
		if cacheable {
			events = append(events, e)
		}
		return emit(e)
	})
	if errors.Is(err, ErrInvalid) || errors.Is(err, errUnbilled) {
		actual = Usage{}
	}
	if err == nil && cacheable {
		c.mu.Lock()
		if len(c.cache) >= 256 {
			for k := range c.cache {
				delete(c.cache, k)
				break
			}
		}
		c.cache[key] = entry{events, time.Now().Add(c.cfg.CacheTTL)}
		c.mu.Unlock()
	}
	return err
}
func (c *Client) image(ctx context.Context, r ImageRequest) (imgs []Image, err error) {
	if r.Prompt == "" {
		return nil, ErrInvalid
	}
	p, id, policy, err := c.route(ctx, r.Model)
	if err != nil {
		return nil, err
	}
	o := Observation{Metadata: MetadataFrom(ctx), Model: r.Model}
	start := time.Now()
	defer func() { c.notify(o, start, err) }()
	u := Usage{Input: len(r.Prompt)}
	finish, err := c.reserve(o.TenantID, policy, u, 1)
	if err != nil {
		return nil, err
	}
	r.Model = id
	imgs, err = p.Image(ctx, r)
	count := len(imgs)
	if errors.Is(err, ErrCapability) || errors.Is(err, ErrInvalid) || errors.Is(err, errUnbilled) {
		err = errors.Join(err, finish(Usage{}, 0))
		return imgs, err
	}
	if err != nil {
		count = 1
	}
	err = errors.Join(err, finish(u, count))
	o.EstimatedUSD = EstimatedCost(policy, u, count)
	return
}

func (c *Client) ClearCache() { c.mu.Lock(); defer c.mu.Unlock(); clear(c.cache) }
