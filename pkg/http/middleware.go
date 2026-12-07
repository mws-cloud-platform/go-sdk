package http

import (
	"net/http"
	"slices"
)

// Middleware represens an HTTP client middlware.
type Middleware func(http.RoundTripper) http.RoundTripper

// Chain groups middlwares together in a chain.
func Chain(middlewares ...Middleware) Middleware {
	return func(rt http.RoundTripper) http.RoundTripper {
		for _, middleware := range slices.Backward(middlewares) {
			rt = middleware(rt)
		}
		return rt
	}
}
