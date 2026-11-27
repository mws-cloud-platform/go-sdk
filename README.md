# MWS Cloud Platform Go SDK

[![PkgGoDev](https://pkg.go.dev/badge/go.mws.cloud/go-sdk)](https://pkg.go.dev/go.mws.cloud/go-sdk)
[![Build](https://go.mws.cloud/badges/mws-cloud-platform/go-sdk)](https://go.mws.cloud/ci/mws-cloud-platform/go-sdk)
[![Go Report Card](https://goreportcard.com/badge/go.mws.cloud/go-sdk)](https://goreportcard.com/report/go.mws.cloud/go-sdk)
![Last Commit](https://img.shields.io/github/last-commit/mws-cloud-platform/go-sdk)
![Go Version](https://img.shields.io/badge/Go-1.25.6%2B-blue)

MWS Cloud Platform SDK for Go.

> ⚠️ SDK is under active development and may make breaking changes.

- [MWS Cloud Platform Go SDK](#mws-cloud-platform-go-sdk)
	- [Installation](#installation)
	- [Getting Started](#getting-started)
	- [Configuration](#configuration)
		- [Environment Variables](#environment-variables)
		- [Functional Options](#functional-options)
	- [Authentication](#authentication)
		- [IAM Token](#iam-token)
		- [Service Account Authorized Key](#service-account-authorized-key)
		- [Custom Credentials Provider](#custom-credentials-provider)
		- [Instance Metadata Service](#instance-metadata-service)
		- [Service Account Impersonation](#service-account-impersonation)
		- [Credentials Caching](#credentials-caching)
	- [Examples](#examples)
	- [Documentation](#documentation)
	- [Get Help](#get-help)
	- [Creators](#creators)
	
## Installation

```shell
go get go.mws.cloud/go-sdk
```

## Getting Started

To get started, you need to setup project with Go modules and install the MWS Go
SDK dependency. This example demonstrates how to list virtual machines inside
the project (see [runnable example](./examples/vm_list_test.go)).

**Setup Project**

```shell
mkdir my-mws-project
cd my-mws-project
go mod init my-mws-project
```

**Install SDK**

```shell
go get go.mws.cloud/go-sdk
```

**Write Code**

Write the following code to `main.go` file:

```go
package main

import (
	"context"
	"fmt"
	"log"


	computeclient "go.mws.cloud/go-sdk/service/compute/client"
	computesdk "go.mws.cloud/go-sdk/service/compute/sdk"
	"go.mws.cloud/go-sdk/mws"
)

func main() {
	ctx := context.Background()

	// Use the default loader to load configuration. It will load configuration
	// from the environment variables and sensible defaults. You can override
	// logic using [mws.LoadSDKOption] functional options. Check the [mws.Load]
	// and [mws.Config] for more details.
	sdk, err := mws.Load(ctx)
	if err != nil {
		log.Fatalln("loading sdk error:", err)
	}
	defer sdk.Close(ctx)

	// Create a new virtual machine client using the provided SDK.
	client, err := computesdk.NewVirtualMachine(ctx, sdk)
	if err != nil {
		log.Panicln("creating client error:", err)
	}

	// List virtual machines with the page size limit.
	virtualMachines, err := client.ListVirtualMachines(ctx, computeclient.ListVirtualMachinesRequest{
		PageSize: new(10),
	})
	if err != nil {
		log.Panicln("listing virtual machines error:", err)
	}

	// Print the virtual machine identifiers.
	fmt.Println("Virtual Machines:")
	for _, vm := range virtualMachines.GetItems() {
		fmt.Println(vm.GetMetadata().GetId())
	}
}
```

**Compile and Run**

Before running the code, make sure you have set project and IAM token in the environment variables:

```
export MWS_PROJECT="your-project"
export MWS_TOKEN="$(mws iam create-token)"
```

Run the code:

```shell
go run main.go
```

Output:

```
Virtual Machines:
compute/projects/your-project/virtualMachines/vm-1
compute/projects/your-project/virtualMachines/vm-2
```

## Configuration

MWS Go SDK requires configuration, like credentials and project identifier. You
can provide this information using environment variables and functional options.

### Environment Variables

- `MWS_BASE_ENDPOINT` - MWS Cloud Platform API base endpoint (default: `https://api.mwsapis.ru`).
- `MWS_PROJECT` - Default project identifier.
- `MWS_ZONE` - Default zone identifier (default: `ru-central1-a`).
- `MWS_TOKEN` - IAM token for authentication. If not empty, it will be used in all client requests that require authentication.
- `MWS_SERVICE_ACCOUNT_AUTHORIZED_KEY_PATH` - Path to the service account authorized key file used for authentication. Has no effect if `MWS_TOKEN` is not empty.
- `MWS_TIMEOUT` - Timeout for all client requests (default: `5s`).
- `MWS_RETRY_MAX_ATTEMPTS` - Maximum attempts for retriable requests (default: `3`; non-positive values use the default). Also available as `Config.RetryMaxAttempts`.
- `MWS_LOG_LEVEL` - If set, enables SDK operations logging at the specified level. Available levels: `debug`, `info`, `warn`, `error`, `fatal`.
- `MWS_TRACE_ENABLED` - Enables recording of additional trace data during logging. Trace output may contain sensitive data and is intended for debugging use only.

### Functional Options

You can also configure SDK using functional options `mws.LoadSDKOption`, for example:

```go
sdk, err := mws.Load(ctx,
	mws.WithDefaultProject("my-project"),
	mws.WithDefaultZone("ru-central1-a"),
	mws.WithTimeout(5 * time.Second),
)
```

Note that functional options have highest priority and overrides behavior based
on the environment variables and configuration defaults.

Service endpoints are resolved through discovery by default. Token issuance
resolves the public service identifier `iam`. Use `WithServiceEndpointResolver`
to provide a custom resolver. `Close` cancels active requests and releases resources.

## Authentication

MWS Go SDK supports various authentication methods.

### IAM Token

You can set [IAM token](https://mws.ru/docs/cloud-platform/iam/sa-get-access-token.html) using the `MWS_TOKEN` environment variable. 

Alternatively, this can be done directly in code:

```go
sdk, err := mws.Load(ctx, mws.WithCredentials(
	credentials.StaticProvider(credentials.Credentials{
		AccessToken: credentials.NewAccessToken("mws-iam-token"),
	}),
))
```

Please note that the token lifetime is limited.

### Service Account Authorized Key

To authenticate as a service account, you can set the path to its [authorized key](https://mws.ru/docs/cloud-platform/iam/keys.html#authkey) using the `MWS_SERVICE_ACCOUNT_AUTHORIZED_KEY_PATH` environment variable.

Alternatively, this can be done directly in code:

```go
key, err := iam.ServiceAccountAuthorizedKeyFromFile("/path/to/key.json")
if err != nil {
	log.Panicln("read service account authorized key from file", err)
}

sdk, err := mws.Load(ctx, mws.WithServiceAccountAuthorizedKey(key))
```

### Custom Credentials Provider

You can completely customize authentication by providing your own [credentials.Provider](https://pkg.go.dev/go.mws.cloud/go-sdk/mws/credentials#Provider) implementation:

```go
sdk, err := mws.Load(ctx, mws.WithCredentials(CustomProvider{}))
```

### Instance Metadata Service

If none of the listed authentication methods is used, SDK will try to detect if the current environment is a Compute VM 
with an [attached service account](https://mws.ru/docs/cloud-platform/compute/general/vm-add-change-delete-sa.html)
by performing a request to the [instance metadata service](https://mws.ru/docs/cloud-platform/compute/general/vm-metadata-overview.html). 
If the request succeeds, SDK will use credentials from the metadata service for authentication.

To select VM service account authentication explicitly, use `mws.WithVMServiceAccount()`.
This skips automatic VM detection and obtains credentials from the metadata service
when a request needs them.

An explicit `mws.WithCredentials` provider takes precedence over all other base
credentials. Otherwise, an explicit VM service account takes precedence over an
explicit service account key, followed by `MWS_TOKEN`, the authorized key file,
and automatic VM detection. Without any credentials, SDK uses anonymous access.

### Service Account Impersonation

Enable impersonation when loading SDK and select the target service account in
the request context. SDK uses the selected base credentials to obtain a token
for the target through the public IAM API:

```go
sdk, err := mws.Load(ctx, mws.WithImpersonation())
if err != nil {
	log.Panicln("load sdk", err)
}
defer sdk.Close(ctx)

ctx = iam.WithServiceAccount(ctx, iam.ServiceAccount{
	Project: "my-project",
	Name:    "target-sa",
})
// Pass ctx to the generated service client method.
```

For a chain of service accounts, use `iam.WithImpersonationChain` instead:

```go
ctx = iam.WithImpersonationChain(ctx,
	iam.ServiceAccount{Project: "my-project", Name: "first-sa"},
	iam.ServiceAccount{Project: "my-project", Name: "target-sa"},
)
```

SDK issues each token using the preceding credentials. Only service accounts can
be impersonated: any other subject in the chain results in an error. Without
a selected service account, SDK uses the base credentials.

`WithImpersonation` also applies to a provider passed to `WithCredentials`.
`mws.Load` resolves the IAM endpoint when impersonation is enabled and returns
an error if it cannot be resolved. Impersonation requires base credentials: with
anonymous access, a selected service account results in an error. Without this
option, SDK ignores a service account in the context and uses the base credentials.

### Credentials Caching

Service account and VM providers use an in-memory credentials cache by default.
Impersonation uses a separate cache for intermediate and target tokens. Both
caches use the existing provider expiration and refresh policy and are released
when SDK is closed.

Use `mws.WithCredentialsCache` to supply the base provider's cache.
The caller owns the supplied cache and closes it after SDK. This option
does not change the behavior of a custom `WithCredentials` provider or the
separate in-memory impersonation cache.
Keep persistent base credentials separate from impersonated tokens.

To disable caching for the SDK-created base provider:

```go
sdk, err := mws.Load(ctx, mws.WithCredentialsCache(credentials.NewNoopCache()))
```

The provider returned by `sdk.CredentialsProvider()` supports
`credentials.Invalidator` when the selected provider implements it. Invalidating
an impersonated provider also invalidates its base provider when supported.

## Examples

Check more examples in the [examples](./examples) directory.

## Documentation

* [MWS Cloud Platform Documentation](https://mws.ru/docs)

## Get Help

Ask for help using the [MWS Cloud Platform Support Center](https://mws.ru/docs/support/about.html).

## Creators

Created and maintained by [MWS Cloud Platform](https://mws.ru/cloud-platform).
