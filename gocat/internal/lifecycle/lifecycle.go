// Package lifecycle reports module readiness without exposing business data.
package lifecycle

import "context"

type key struct{}
type healthKey struct{}

func WithHealth(ctx context.Context, report func(error)) context.Context {
	return context.WithValue(ctx, healthKey{}, report)
}
func Health(ctx context.Context, err error) {
	if report, ok := ctx.Value(healthKey{}).(func(error)); ok && ctx.Err() == nil {
		report(err)
	}
}

func WithReady(ctx context.Context, ready func()) context.Context {
	return context.WithValue(ctx, key{}, ready)
}

func Ready(ctx context.Context) {
	if ready, ok := ctx.Value(key{}).(func()); ok {
		ready()
	}
}
