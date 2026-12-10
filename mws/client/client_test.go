package client_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	commonclient "go.mws.cloud/go-sdk/internal/client"
	"go.mws.cloud/go-sdk/mws"
	sdkclient "go.mws.cloud/go-sdk/mws/client"
)

func TestOptionAliasIdentity(t *testing.T) {
	t.Parallel()

	var _ interface{ ClientOptions() []sdkclient.Option } = (*mws.SDK)(nil)

	require.Equal(t, reflect.TypeFor[commonclient.Option](), reflect.TypeFor[sdkclient.Option]())

	sdkOpts := []sdkclient.Option{commonclient.WithHTTPClient(nil)}
	acceptCommonOptions := func(opts []commonclient.Option) int { return len(opts) }
	require.Equal(t, 1, acceptCommonOptions(sdkOpts))
}

func TestErrorAliasIdentity(t *testing.T) {
	t.Parallel()

	require.Equal(t, reflect.TypeFor[commonclient.Error](), reflect.TypeFor[sdkclient.Error]())

	cause := errors.New("backend unavailable")
	wrapped := fmt.Errorf("request failed: %w", commonclient.Error{
		Err:       cause,
		RequestID: "req-123",
		TraceID:   "trace-456",
	})

	var target sdkclient.Error
	require.ErrorAs(t, wrapped, &target)
	require.ErrorIs(t, target, cause)
	require.Equal(t, "req-123", target.RequestID)
	require.Equal(t, "req-123", target.GetRequestID())
	require.Equal(t, "trace-456", target.TraceID)
	require.Equal(t, "trace-456", target.GetTraceID())
}
