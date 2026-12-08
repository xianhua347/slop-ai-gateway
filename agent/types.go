package agent

import (
	"context"
	"iter"

	"github.com/xianhua347/slop-ai-gateway/gateway"
)

// Model values retain their provider data when passed between model calls.
type Message = gateway.Message
type Call = gateway.Call
type Usage = gateway.Usage
type ModelEvent = gateway.Event
type Result = gateway.Result
type GeneratedImage = gateway.Image

type Metadata = gateway.Metadata

func WithMetadata(ctx context.Context, meta Metadata) context.Context {
	return gateway.WithMetadata(ctx, meta)
}

func MetadataFrom(ctx context.Context) Metadata { return gateway.MetadataFrom(ctx) }

// Stream is a single-use agent run. Result keeps the last step's reply and
// accumulates usage and generated images across every step.
type Stream struct{ events gateway.Stream }

func (s Stream) Events() iter.Seq2[ModelEvent, error] { return s.events.Events() }
func (s Stream) Text() iter.Seq2[string, error]       { return s.events.Text() }
func (s Stream) Result() (Result, error) {
	var result Result
	for event, err := range s.Events() {
		if err != nil {
			return result, err
		}
		collect(&result, event)
	}
	return result, nil
}
