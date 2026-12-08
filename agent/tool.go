package agent

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/xianhua347/slop-ai-gateway/internal/jsonschema"
)

// Tool binds a model-visible declaration to its local handler.
type Tool struct {
	Name, Description string
	Parameters        map[string]any
	Run               func(context.Context, json.RawMessage) (any, error)
}

func NewTool[In, Out any](name, description string, run func(context.Context, In) (Out, error)) (Tool, error) {
	s, err := jsonschema.For[In]()
	if err != nil {
		return Tool{}, err
	}
	if s["type"] != "object" || run == nil || name == "" {
		return Tool{}, errors.New("tool requires a name, object input and handler")
	}
	return Tool{name, description, s, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var in In
		if err := jsonschema.Decode(raw, s, &in); err != nil {
			return nil, err
		}
		return run(ctx, in)
	}}, nil
}
