package ai

import (
	"context"
	"net/http"

	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/internal/jsonschema"
)

type Tool = agent.Tool
type TextRequest = agent.TextRequest

var ErrStepLimit = agent.ErrStepLimit

func NewTool[In, Out any](name, description string, run func(context.Context, In) (Out, error)) (Tool, error) {
	return agent.NewTool(name, description, run)
}

func GenerateText(ctx context.Context, r TextRequest) (Result, error) {
	return agent.TextEvents(ctx, r).Result()
}

func StreamText(ctx context.Context, r TextRequest) Stream {
	r.Stream = true
	return agent.TextEvents(ctx, r)
}

func GenerateObject[T any](ctx context.Context, r TextRequest) (out T, err error) {
	r.Schema, err = jsonschema.For[T]()
	if err != nil {
		return
	}
	res, err := GenerateText(ctx, r)
	if err != nil {
		return out, err
	}
	err = jsonschema.Decode([]byte(res.Text), r.Schema, &out)
	return
}

// MCPTools discovers executable tools on a trusted MCP server.
func MCPTools(ctx context.Context, endpoint string, client *http.Client) ([]Tool, error) {
	return agent.MCPTools(ctx, endpoint, client)
}
