// Package imds (Instance Metadata Service) provides helpers for reading Compute Engine instance metadata.
package imds

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdhttp "net/http"
	"strings"
	"time"

	"go.mws.cloud/util-toolset/pkg/os/env"

	"go.mws.cloud/go-sdk/pkg/http"
)

const (
	metadataHost    = "169.254.169.254"
	metadataHostEnv = "MWS_COMPUTE_METADATA_HOST"
	metadataPath    = "/computeMetadata/v1/"

	metadataTimeout    = 500 * time.Millisecond
	metadataTimeoutEnv = "MWS_COMPUTE_METADATA_CLIENT_TIMEOUT"

	metadataFlavorHeader = "Metadata-Flavor"
	metadataFlavorValue  = "Google"
)

// HTTPClient is a minimal HTTP transport used by [Client].
type HTTPClient interface {
	Do(*stdhttp.Request) (*stdhttp.Response, error)
}

// Client is an Instance Metadata Service client.
type Client struct {
	env    env.Env
	client HTTPClient
}

// NewClient creates a new Instance Metadata Service client.
func NewClient(opts ...Option) Client {
	c := Client{}

	for _, opt := range opts {
		opt(&c)
	}

	if c.env == nil {
		c.env = env.RealEnv{}
	}
	if c.client == nil {
		c.client = http.NewClient()
	}

	return c
}

// GetWithContext fetches metadata value by key from the instance metadata service.
//
// Values are fetched from the:
//
//	http://${MWS_COMPUTE_METADATA_HOST}/computeMetadata/v1/{key}
//
// If the MWS_COMPUTE_METADATA_HOST is not set, default 169.254.169.254 is used.
//
// If MWS_COMPUTE_METADATA_CLIENT_TIMEOUT is not set, default 500ms timeout is
// used. Also use context for additional timeouts.
//
// Non-200 responses are returned as [Error].
func (c Client) GetWithContext(ctx context.Context, key string) (_ string, err error) {
	host := metadataHost
	if hostEnv, ok := c.env.LookupEnv(metadataHostEnv); ok {
		host = hostEnv
	}

	timeout := metadataTimeout
	if timeoutEnv, ok := c.env.LookupEnv(metadataTimeoutEnv); ok {
		timeout, err = time.ParseDuration(timeoutEnv)
		if err != nil {
			return "", fmt.Errorf("parse compute metadata client timeout: %w", err)
		}
	}

	key = strings.TrimLeft(key, "/")
	host = strings.TrimRight(host, "/")
	addr := "http://" + host + metadataPath + key

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := stdhttp.NewRequestWithContext(ctx, stdhttp.MethodGet, addr, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set(metadataFlavorHeader, metadataFlavorValue)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}

	defer func() {
		cErr := resp.Body.Close()
		if cErr != nil {
			err = errors.Join(err, cErr)
		}
	}()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != stdhttp.StatusOK {
		return "", Error{
			Code:    resp.StatusCode,
			Message: string(body),
		}
	}

	return string(body), nil
}

// Error represents an IMDS response with a non-OK status code.
type Error struct {
	// Code is the HTTP response status code.
	Code int
	// Message is the server response message.
	Message string
}

func (e Error) Error() string {
	return fmt.Sprintf("%s (code: %d)", e.Message, e.Code)
}
