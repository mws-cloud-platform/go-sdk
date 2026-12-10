// Package client exposes the SDK client types needed by the standalone mws-cli.
// In go-sdk, the original types live in internal/client, whose imports are
// restricted to go-sdk. These aliases let mws-cli use the same Go types.
package client

import commonclient "go.mws.cloud/go-sdk/internal/client"

// Option configures a service client. The alias gives the CLI SDK interface's
// ClientOptions method the same return type as mws.SDK.ClientOptions.
type Option = commonclient.Option

// Error wraps a service client error with its request and trace IDs.
// The alias lets mws-cli match errors returned by the SDK using errors.As
// and read those IDs.
type Error = commonclient.Error
