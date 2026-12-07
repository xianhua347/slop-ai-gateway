package gateway

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakeProvider struct {
	calls atomic.Int32
	fn    func(TextRequest, func(Event) error) error
}

func (f *fakeProvider) Text(_ context.Context, r TextRequest, _ bool, y func(Event) error) error {
	f.calls.Add(1)
	return f.fn(r, y)
}
func (f *fakeProvider) Image(context.Context, ImageRequest) ([]Image, error) {
	return nil, ErrCapability
}
func TestReActAndObject(t *testing.T) {
	type input struct {
		Count int `json:"count" description:"Quantity"`
	}
	type answer struct {
		Total int `json:"total"`
	}
	tool, err := NewTool("double", "double an integer", func(ctx context.Context, in input) (int, error) { return in.Count * 2, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Run(context.Background(), []byte(`{}`)); err == nil {
		t.Fatal("missing tool argument")
	}
	f := &fakeProvider{fn: func(r TextRequest, y func(Event) error) error {
		if r.Schema["properties"] == nil || r.Tools[0].Parameters["required"] == nil {
			t.Fatal("missing schema")
		}
		if len(r.Messages) == 1 {
			if err := y(Event{Type: "text", Text: "checking"}); err != nil {
				return err
			}
			return y(Event{Type: "tool_call", Call: &Call{ID: "1", Name: "double", Arguments: `{"count":3}`}})
		}
		m := r.Messages[len(r.Messages)-1]
		if m.Content != "6" || m.Role != "tool" || m.CallID != "1" {
			t.Fatalf("%+v", m)
		}
		return y(Event{Type: "text", Text: `{"total":6}`})
	}}
	ctx := WithClient(context.Background(), New(Config{Providers: map[string]Provider{"test": f}}))
	got, err := GenerateObject[answer](ctx, TextRequest{Model: "test/m", Prompt: "double", Tools: []Tool{tool}, MaxSteps: 2})
	if err != nil || got.Total != 6 || f.calls.Load() != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}
func TestTenantIsolationAndQuota(t *testing.T) {
	f := &fakeProvider{fn: func(r TextRequest, y func(Event) error) error {
		if err := y(Event{Type: "usage", Usage: &Usage{2, 1}}); err != nil {
			return err
		}
		return y(Event{Type: "text", Text: "hello"})
	}}
	c := New(Config{Providers: map[string]Provider{"test": f}, Aliases: map[string]string{"alias": "test/m"}, CacheTTL: time.Minute, Tenants: map[string]Policy{"a": {Models: []string{"test/m"}}, "b": {Models: []string{"test/m"}}, "limited": {Models: []string{"*"}, TokensPerMinute: 1}, "budget": {Models: []string{"*"}, BudgetUSD: 0.01, OutputUSDPerMillion: 1000}}})
	call := func(tenant string) error {
		ctx := WithMetadata(WithClient(context.Background(), c), Metadata{TenantID: tenant})
		_, err := GenerateText(ctx, TextRequest{Model: "alias", Prompt: "hi"})
		return err
	}
	for _, id := range []string{"a", "a", "b"} {
		if err := call(id); err != nil {
			t.Fatal(err)
		}
	}
	if f.calls.Load() != 2 {
		t.Fatal("tenant cache isolation")
	}
	if !errors.Is(call("unknown"), ErrDenied) || !errors.Is(call("limited"), ErrLimit) || !errors.Is(call("budget"), ErrLimit) {
		t.Fatal("policy enforcement")
	}
}
func TestConcurrentReservation(t *testing.T) {
	c := New(Config{})
	p := Policy{TokensPerMinute: 10, BudgetUSD: 0.01, OutputUSDPerMillion: 1000}
	done, err := c.reserve("a", p, Usage{Output: 10}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.reserve("a", p, Usage{Output: 1}, 0); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	done(Usage{Output: 2}, 0)
	if _, err := c.reserve("a", p, Usage{Output: 8}, 0); err != nil {
		t.Fatal(err)
	}
}
