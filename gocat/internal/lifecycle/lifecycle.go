// Package lifecycle reports module readiness without exposing business data.
package lifecycle

import "context"

type key struct{}

func WithReady(ctx context.Context, ready func()) context.Context {
	return context.WithValue(ctx, key{}, ready)
}

func Ready(ctx context.Context) {
	if ready, ok := ctx.Value(key{}).(func()); ok {
		ready()
	}
}
