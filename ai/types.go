package ai

import (
	"context"

	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

// Messages and events use the same representation throughout an agent run.
type Message = agent.Message
type Call = agent.Call
type Usage = agent.Usage
type Event = agent.ModelEvent
type Result = agent.Result
type Stream = agent.Stream
type ChainEvent = agent.Event

// GeneratedImage is an output from an Image generator.
type GeneratedImage = agent.GeneratedImage
type ImageToolResult = agent.ImageToolResult
type ImageEvent = gateway.ImageEvent

const (
	ImagePreview   = gateway.ImagePreview
	ImageCompleted = gateway.ImageCompleted
)

type Memory = agent.Memory
type LocalMemory = agent.LocalMemory
type Session = agent.Session
type State = agent.State
type Metadata = agent.Metadata

// WithMetadata propagates trusted request identity through tools, model calls and memory.
func WithMetadata(ctx context.Context, meta Metadata) context.Context {
	return agent.WithMetadata(ctx, meta)
}
func MetadataFrom(ctx context.Context) Metadata { return agent.MetadataFrom(ctx) }

// Use errors.Is to distinguish gateway policy failures from orchestration errors.
var (
	ErrDenied     = gateway.ErrDenied
	ErrLimit      = gateway.ErrLimit
	ErrInvalid    = gateway.ErrInvalid
	ErrCapability = gateway.ErrCapability
	ErrConflict   = agent.ErrConflict
)
