package imds

import "go.mws.cloud/util-toolset/pkg/os/env"

// Option represents IMDS client configuration option.
type Option func(*Client)

// WithEnv sets the environment.
func WithEnv(e env.Env) Option {
	return func(c *Client) {
		c.env = e
	}
}

// WithHTTPClient sets the HTTP client.
func WithHTTPClient(client HTTPClient) Option {
	return func(c *Client) {
		c.client = client
	}
}
