package mws

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"time"

	"go.mws.cloud/util-toolset/pkg/os/env"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"

	commonclient "go.mws.cloud/go-sdk/internal/client"
	"go.mws.cloud/go-sdk/mws/credentials"
	"go.mws.cloud/go-sdk/mws/endpoints"
	"go.mws.cloud/go-sdk/mws/iam"
	"go.mws.cloud/go-sdk/mws/retry"
	mwshttp "go.mws.cloud/go-sdk/pkg/http"
	"go.mws.cloud/go-sdk/pkg/imds"
	iamclient "go.mws.cloud/go-sdk/service/iam/client/http"
)

// LoadSDKOption is a functional option that sets SDK load options.
type LoadSDKOption func(*loadSDKOptions)

// WithEnv sets the environment loader.
func WithEnv(env env.Env) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.env = env
	}
}

// WithDefaultProject sets a default project.
func WithDefaultProject(project string) LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.defaultProject = project
	}
}

// WithDefaultZone sets a default zone.
func WithDefaultZone(zone string) LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.defaultZone = zone
	}
}

// WithDefaultBaseEndpoint sets default base endpoint.
func WithDefaultBaseEndpoint(endpoint string) LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.defaultBaseEndpoint = endpoint
	}
}

// WithTraceEnabled enables tracing logs.
func WithTraceEnabled() LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.traceEnabled = true
	}
}

// WithUserAgent sets user agent.
func WithUserAgent(userAgent string) LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.userAgent = userAgent
	}
}

// WithLogger sets the logger.
func WithLogger(logger *zap.Logger) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.logger = logger
	}
}

// WithTracerProvider sets the tracer provider.
func WithTracerProvider(tracerProvider trace.TracerProvider) LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.tracerProvider = tracerProvider
	}
}

// WithConfig sets the SDK config.
func WithConfig(config Config) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.config = &config
	}
}

// WithHTTPClient sets the HTTP client.
func WithHTTPClient(client HTTPClient) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.client = client
	}
}

// WithHTTPTransport sets the HTTP transport. Has no effect if [WithHTTPClient]
// is used.
func WithHTTPTransport(transport http.RoundTripper) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.transport = transport
	}
}

// WithTimeout sets the timeout for all client requests.
func WithTimeout(timeout time.Duration) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.timeout = timeout
	}
}

// WithRetryer sets the retryer.
func WithRetryer(retryer retry.Retryer) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.retryer = retryer
	}
}

// WithServiceEndpointResolver sets the service endpoint resolver.
func WithServiceEndpointResolver(resolver endpoints.ServiceEndpointResolver) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.serviceEndpointResolver = resolver
	}
}

// WithServiceAccountAuthorizedKey sets the service account authorized key. It
// would be used by the default credentials provider.
func WithServiceAccountAuthorizedKey(v iam.ServiceAccountAuthorizedKey) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.serviceAccountAuthorizedKey = &v
	}
}

// WithVMServiceAccount uses credentials for the service account attached to the
// current Compute VM. It overrides default credentials selection, including an
// authorized key or token. [WithCredentials] takes precedence over this option.
func WithVMServiceAccount() LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.vmServiceAccount = true
	}
}

// WithCredentials sets the credentials provider, overriding default credentials
// selection. The SDK closes the provider if it implements [credentials.Closer].
func WithCredentials(provider credentials.Provider) LoadSDKOption {
	return func(c *loadSDKOptions) {
		c.credentials = provider
	}
}

// WithCredentialsCache sets the cache for SDK-created service account and VM
// credentials providers. A nil cache uses the provider's default in-memory cache.
// The caller owns the supplied cache. This option does not affect a provider
// passed to [WithCredentials] or the impersonation cache.
func WithCredentialsCache(cache credentials.Cache) LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.credentialsCache = cache
	}
}

// WithImpersonation enables service account impersonation over the
// selected credentials, including a provider passed to [WithCredentials]. The
// target service account or chain is taken from the request context; see
// [iam.WithServiceAccount] and [iam.WithImpersonationChain]. Without this option
// SDK uses the base credentials and ignores the target in the context. [Load]
// resolves the IAM endpoint and returns an error if it cannot be resolved.
func WithImpersonation() LoadSDKOption {
	return func(o *loadSDKOptions) {
		o.impersonation = true
	}
}

type loadSDKOptions struct {
	env                         env.Env
	config                      *Config
	defaultProject              string
	defaultZone                 string
	defaultBaseEndpoint         string
	traceEnabled                bool
	userAgent                   string
	timeout                     time.Duration
	logger                      *zap.Logger
	tracerProvider              trace.TracerProvider
	client                      HTTPClient
	transport                   http.RoundTripper
	retryer                     retry.Retryer
	serviceEndpointResolver     endpoints.ServiceEndpointResolver
	serviceAccountAuthorizedKey *iam.ServiceAccountAuthorizedKey
	credentials                 credentials.Provider
	vmServiceAccount            bool
	credentialsCache            credentials.Cache
	impersonation               bool
	iamClientConfig             *commonclient.Config
}

func newLoadSDKOptions() *loadSDKOptions {
	return &loadSDKOptions{
		env:       env.RealEnv{},
		transport: mwshttp.DefaultTransport(),
	}
}

func (o *loadSDKOptions) build(ctx context.Context) (*SDK, error) {
	sdk := &SDK{}
	o.setOpts(sdk)
	if err := o.setDefaults(ctx, sdk); err != nil {
		return nil, errors.Join(err, sdk.Close(context.WithoutCancel(ctx)))
	}
	return sdk, nil
}

func (o *loadSDKOptions) setOpts(sdk *SDK) {
	sdk.defaultProject = o.defaultProject
	sdk.defaultZone = o.defaultZone
	sdk.traceEnabled = o.traceEnabled
	if o.logger != nil {
		sdk.logger = o.logger
	}
	if o.tracerProvider != nil {
		sdk.tracerProvider = o.tracerProvider
	}
	if o.client != nil {
		sdk.client = o.client
	}
	if o.retryer != nil {
		sdk.retryer = o.retryer
	}
	if o.serviceEndpointResolver != nil {
		sdk.serviceEndpointResolver = o.serviceEndpointResolver
	}
	if o.credentials != nil {
		sdk.credentials = o.credentials
	}
}

func (o *loadSDKOptions) setDefaults(ctx context.Context, sdk *SDK) (err error) {
	if o.config == nil {
		if o.config, err = LoadConfig(LoadConfigWithEnv(o.env)); err != nil {
			return fmt.Errorf("load config: %w", err)
		}
	}
	if sdk.defaultProject == "" {
		sdk.defaultProject = o.config.Project
	}
	if sdk.defaultZone == "" {
		sdk.defaultZone = o.config.Zone
	}
	if !sdk.traceEnabled {
		sdk.traceEnabled = o.config.TraceEnabled
	}
	sdk.retryMaxAttempts = o.config.RetryMaxAttempts
	if sdk.logger == nil {
		sdk.logger, err = o.buildLogger(o.config.LogLevel)
		if err != nil {
			return fmt.Errorf("build logger: %w", err)
		}
	}
	if sdk.tracerProvider == nil {
		sdk.tracerProvider = otel.GetTracerProvider()
	}
	if sdk.client == nil {
		sdk.client = o.buildClient(sdk)
	}

	sdk.client, sdk.clientCancel = newCancelableClient(sdk.client)

	if sdk.retryer == nil {
		sdk.retryer = retry.NewStandardRetry()
	}
	if sdk.serviceEndpointResolver == nil {
		sdk.serviceEndpointResolver = o.buildServiceEndpointResolver(sdk.logger, sdk.client)
	}
	return o.setCredentials(ctx, sdk)
}

func (o *loadSDKOptions) setCredentials(ctx context.Context, sdk *SDK) (err error) {
	if sdk.credentials == nil {
		if sdk.credentials, err = o.buildCredentials(ctx, sdk); err != nil {
			return fmt.Errorf("build credentials: %w", err)
		}
	}
	if o.impersonation {
		provider, err := o.buildImpersonateProvider(ctx, sdk)
		if err != nil {
			return fmt.Errorf("build impersonate provider: %w", err)
		}
		sdk.credentials = provider
	}
	return nil
}

func (o *loadSDKOptions) buildLogger(level string) (*zap.Logger, error) {
	if level == "" {
		return zap.NewNop(), nil
	}

	lvl, err := zap.ParseAtomicLevel(o.config.LogLevel)
	if err != nil {
		return nil, fmt.Errorf("parse log level: %w", err)
	}

	cfg := zap.NewProductionConfig()
	cfg.Level = lvl
	logger, err := cfg.Build()
	if err != nil {
		return nil, err
	}

	return logger.Named("sdk"), nil
}

func (o *loadSDKOptions) buildClient(sdk *SDK) *http.Client {
	return &http.Client{
		Timeout: o.getTimeout(),
		Transport: mwshttp.Chain(
			mwshttp.Otel(
				otelhttp.WithTracerProvider(sdk.tracerProvider),
				otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator(
					propagation.TraceContext{},
					propagation.Baggage{},
				)),
			),
			mwshttp.RequestIDInjector,
			mwshttp.IdempotencyTokenInjector,
			mwshttp.RetryAttemptInjector,
			mwshttp.UserAgentInjector(o.getUserAgent()),
		)(o.transport),
	}
}

func (o *loadSDKOptions) getTimeout() time.Duration {
	return cmp.Or(o.timeout, o.config.Timeout, DefaultTimeout)
}

func (o *loadSDKOptions) getUserAgent() string {
	if o.userAgent != "" {
		return o.userAgent
	}

	version := "unknown"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}

	return "mws/go-sdk/" + version
}

func (o *loadSDKOptions) buildCredentials(ctx context.Context, sdk *SDK) (credentials.Provider, error) {
	switch {
	case o.vmServiceAccount:
		return o.buildVMServiceAccountCredentials(sdk), nil
	case o.serviceAccountAuthorizedKey != nil:
		return o.buildServiceAccountAuthorizedKeyCredentials(ctx, sdk, *o.serviceAccountAuthorizedKey)
	case o.config.Token != "":
		return credentials.StaticProvider(credentials.Credentials{
			AccessToken: credentials.NewAccessToken(o.config.Token),
		}), nil
	case o.config.ServiceAccountAuthorizedKeyPath != "":
		key, err := iam.ServiceAccountAuthorizedKeyFromFile(o.config.ServiceAccountAuthorizedKeyPath)
		if err != nil {
			return nil, fmt.Errorf("read service account authorized key from file: %w", err)
		}
		return o.buildServiceAccountAuthorizedKeyCredentials(ctx, sdk, key)
	case onComputeVMWithSA(ctx, sdk.client, o.env):
		return o.buildVMServiceAccountCredentials(sdk), nil
	default:
		return credentials.AnonymousProvider(), nil
	}
}

func (o *loadSDKOptions) buildServiceAccountAuthorizedKeyCredentials(
	ctx context.Context,
	sdk *SDK,
	key iam.ServiceAccountAuthorizedKey,
) (credentials.Provider, error) {
	config, err := o.buildIAMClientConfig(ctx, sdk)
	if err != nil {
		return nil, err
	}

	tokenIssuer := iamclient.NewIssueServiceAccountToken(*config)
	return credentials.NewServiceAccountProvider(key, tokenIssuer,
		credentials.WithServiceAccountProviderLogger(sdk.logger),
		credentials.WithServiceAccountProviderCache(o.credentialsCache),
	), nil
}

func (o *loadSDKOptions) buildImpersonateProvider(ctx context.Context, sdk *SDK) (credentials.Provider, error) {
	config, err := o.buildIAMClientConfig(ctx, sdk)
	if err != nil {
		return nil, err
	}

	return credentials.NewServiceAccountImpersonateProvider(sdk.credentials, iamclient.NewIssueServiceAccountToken(*config),
		credentials.WithServiceAccountImpersonateProviderLogger(sdk.logger),
	), nil
}

// buildIAMClientConfig resolves IAM once per Load: a service account key with
// impersonation needs the same client config twice.
func (o *loadSDKOptions) buildIAMClientConfig(ctx context.Context, sdk *SDK) (*commonclient.Config, error) {
	if o.iamClientConfig != nil {
		return o.iamClientConfig, nil
	}

	endpoint, err := sdk.serviceEndpointResolver.Resolve(ctx, "iam")
	if err != nil {
		return nil, fmt.Errorf("resolve iam service endpoint: %w", err)
	}

	o.iamClientConfig, err = commonclient.NewClientConfig(string(endpoint), commonclient.WithHTTPClient(sdk.client))
	if err != nil {
		return nil, fmt.Errorf("create iam client config: %w", err)
	}

	return o.iamClientConfig, nil
}

func (o *loadSDKOptions) buildVMServiceAccountCredentials(sdk *SDK) credentials.Provider {
	metadataProvider := imds.NewClient(imds.WithEnv(o.env), imds.WithHTTPClient(sdk.client))
	return credentials.NewVMServiceAccountProvider(metadataProvider,
		credentials.WithVMServiceAccountProviderLogger(sdk.logger),
		credentials.WithVMServiceAccountProviderCache(o.credentialsCache),
	)
}

func (o *loadSDKOptions) buildServiceEndpointResolver(logger *zap.Logger, client HTTPClient) endpoints.ServiceEndpointResolver {
	endpoint := endpoints.Endpoint(cmp.Or(o.defaultBaseEndpoint, o.config.BaseEndpoint))
	discoveryClient := endpoints.NewHTTPDiscoveryClient(logger, client, endpoint)
	return endpoints.NewDiscoveryServiceEndpointResolver(discoveryClient)
}

type httpClientFunc func(*http.Request) (*http.Response, error)

func (fn httpClientFunc) Do(r *http.Request) (*http.Response, error) { return fn(r) }

func newCancelableClient(client HTTPClient) (HTTPClient, func()) {
	if client == nil {
		panic("HTTPClient is nil")
	}

	clientCtx, clientCancel := context.WithCancel(context.Background())

	result := httpClientFunc(func(request *http.Request) (*http.Response, error) {
		if clientCtx.Err() != nil {
			return nil, ErrSDKClosed
		}

		ctx, cancel := context.WithCancelCause(request.Context())

		context.AfterFunc(clientCtx, func() { cancel(ErrSDKClosed) })

		result, err := client.Do(request.WithContext(ctx))
		switch {
		case err == nil:
			return result, nil
		case errors.Is(err, context.Canceled):
			return nil, context.Cause(ctx)
		default:
			return nil, err
		}
	})

	closer, ok := client.(closeIdler)
	if !ok {
		closer = noopCloser{}
	}

	return &struct {
		HTTPClient
		closeIdler
	}{result, closer}, clientCancel
}

type closeIdler interface{ CloseIdleConnections() }

type noopCloser struct{}

func (noopCloser) CloseIdleConnections() {}

func onComputeVMWithSA(ctx context.Context, client HTTPClient, env env.Env) bool {
	serviceAccountRef, err := imds.NewClient(imds.WithEnv(env), imds.WithHTTPClient(client)).GetVMServiceAccount(ctx)
	return err == nil && serviceAccountRef != ""
}
