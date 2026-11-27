package iam

import "context"

type impersonationChainCtxKey struct{}

// Impersonable represents an entity that can be used in impersonation chain.
type Impersonable interface {
	impersonable()
}

// WithImpersonationChain creates a new context with the given impersonation
// chain.
func WithImpersonationChain(ctx context.Context, chain ...Impersonable) context.Context {
	return context.WithValue(ctx, impersonationChainCtxKey{}, chain)
}

// ImpersonationChainFromContext retrieves the impersonation chain from the
// context.
func ImpersonationChainFromContext(ctx context.Context) ([]Impersonable, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(impersonationChainCtxKey{}).([]Impersonable)
	if !ok {
		return nil, false
	}
	return v, true
}
