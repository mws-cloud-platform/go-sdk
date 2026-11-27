package credentials_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"go.mws.cloud/go-sdk/mws/credentials"
	mockcredentials "go.mws.cloud/go-sdk/mws/credentials/mocks"
	"go.mws.cloud/go-sdk/mws/iam"
	"go.mws.cloud/go-sdk/pkg/apimodels/sensitive"
	"go.mws.cloud/go-sdk/pkg/clock/fakeclock"
	"go.mws.cloud/go-sdk/service/iam/client"
	mockclient "go.mws.cloud/go-sdk/service/iam/client/mocks"
	"go.mws.cloud/go-sdk/service/iam/model"
)

func TestServiceAccountImpersonateProvider_targets(t *testing.T) {
	a := iam.ServiceAccount{Project: "project", Name: "a"}
	b := iam.ServiceAccount{Project: "project", Name: "b"}
	for _, tc := range []struct {
		name     string
		context  func(context.Context) context.Context
		accounts []iam.ServiceAccount
	}{
		{name: "no target", context: func(ctx context.Context) context.Context { return ctx }},
		{name: "single account", context: func(ctx context.Context) context.Context { return iam.WithServiceAccount(ctx, a) }, accounts: []iam.ServiceAccount{a}},
		{name: "chain overrides single account", context: func(ctx context.Context) context.Context {
			return iam.WithImpersonationChain(iam.WithServiceAccount(ctx, a), b, a)
		}, accounts: []iam.ServiceAccount{b, a}},
		{name: "empty chain overrides single account", context: func(ctx context.Context) context.Context {
			return iam.WithImpersonationChain(iam.WithServiceAccount(ctx, a))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			ctx := tc.context(t.Context())
			cl := fakeclock.NewFake()
			base := mockcredentials.NewMockProvider(ctrl)
			want := credentials.Credentials{AccessToken: credentials.NewAccessToken("base"), ExpiresAt: cl.Now().Add(time.Hour)}
			base.EXPECT().Provide(ctx).Return(want, nil)
			issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
			var calls []any
			for _, account := range tc.accounts {
				request := impersonationTokenRequest(account, want.AccessToken.Value())
				want = credentials.Credentials{AccessToken: credentials.NewAccessToken(account.Name), ExpiresAt: cl.Now().Add(credentials.DefaultTokenTTL)}
				calls = append(calls, issuer.EXPECT().IssueServiceAccountTokenV2(ctx, request).
					Return(impersonationTokenResponse(want.AccessToken.Value(), nil), nil))
			}
			gomock.InOrder(calls...)
			p := credentials.NewServiceAccountImpersonateProvider(base, issuer,
				credentials.WithServiceAccountImpersonateProviderClock(cl),
				credentials.WithServiceAccountImpersonateProviderCache(credentials.NewNoopCache()),
			)

			got, err := p.Provide(ctx)
			require.NoError(t, err)
			requireCredentialsEqual(t, want, got)
		})
	}
}

func TestServiceAccountImpersonateProvider_rejectsInvalidSubjects(t *testing.T) {
	a := iam.ServiceAccount{Project: "project", Name: "a"}
	for _, tc := range []struct {
		name    string
		context func(context.Context) context.Context
		message string
	}{
		{name: "nil chain subject", context: func(ctx context.Context) context.Context {
			return iam.WithImpersonationChain(ctx, a, nil)
		}, message: "invalid impersonation subject 2: <nil> is not a service account"},
		{name: "missing project", context: func(ctx context.Context) context.Context {
			return iam.WithServiceAccount(ctx, iam.ServiceAccount{Name: "a"})
		}, message: "incomplete service account"},
		{name: "missing name", context: func(ctx context.Context) context.Context {
			return iam.WithServiceAccount(ctx, iam.ServiceAccount{Project: "project"})
		}, message: "incomplete service account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			base := struct {
				credentials.Provider
				credentials.Invalidator
			}{Provider: mockcredentials.NewMockProvider(ctrl), Invalidator: mockcredentials.NewMockInvalidator(ctrl)}
			p := credentials.NewServiceAccountImpersonateProvider(base, mockclient.NewMockIssueServiceAccountToken(ctrl),
				credentials.WithServiceAccountImpersonateProviderCache(credentials.NewNoopCache()))
			ctx := tc.context(t.Context())

			got, err := p.Provide(ctx)
			require.ErrorContains(t, err, tc.message)
			requireCredentialsEqual(t, credentials.Credentials{}, got)
			require.ErrorContains(t, p.InvalidateCredentials(ctx), tc.message)
		})
	}
}

func TestServiceAccountImpersonateProvider_anonymousBase(t *testing.T) {
	t.Parallel()
	// The issuer has no expected calls: an anonymous base must not reach IAM.
	p := credentials.NewServiceAccountImpersonateProvider(
		credentials.AnonymousProvider(),
		mockclient.NewMockIssueServiceAccountToken(gomock.NewController(t)),
	)
	t.Cleanup(func() { require.NoError(t, p.Close(context.WithoutCancel(t.Context()))) })

	creds, err := p.Provide(t.Context())
	require.NoError(t, err)
	require.Empty(t, creds.AccessToken.Value())

	account := iam.ServiceAccount{Project: "project", Name: "a"}
	_, err = p.Provide(iam.WithServiceAccount(t.Context(), account))
	require.ErrorContains(t, err, "requires non-anonymous base credentials")
}

func TestServiceAccountImpersonateProvider_errors(t *testing.T) {
	for _, failedHop := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("hop %d", failedHop), func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			a := iam.ServiceAccount{Project: "project", Name: "a"}
			b := iam.ServiceAccount{Project: "project", Name: "b"}
			ctx := iam.WithImpersonationChain(t.Context(), a, b)
			base := mockcredentials.NewMockProvider(ctrl)
			issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
			failure := errors.New("token unavailable")
			if failedHop == 0 {
				base.EXPECT().Provide(ctx).Return(credentials.Credentials{}, failure)
			} else {
				base.EXPECT().Provide(ctx).Return(credentials.Credentials{AccessToken: credentials.NewAccessToken("base")}, nil)
				if failedHop == 1 {
					issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).Return(nil, failure)
				} else {
					gomock.InOrder(
						issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).Return(impersonationTokenResponse("a", nil), nil),
						issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(b, "a")).Return(nil, failure),
					)
				}
			}
			p := credentials.NewServiceAccountImpersonateProvider(base, issuer,
				credentials.WithServiceAccountImpersonateProviderCache(credentials.NewNoopCache()))

			got, err := p.Provide(ctx)
			require.ErrorIs(t, err, failure)
			requireCredentialsEqual(t, credentials.Credentials{}, got)
		})
	}
}

func TestServiceAccountImpersonateProvider_cacheIsolation(t *testing.T) {
	ctrl := gomock.NewController(t)
	cl := fakeclock.NewFake()
	cache := &impersonationCache{DumbCache: credentials.NewDumbCache(credentials.WithClockCache(cl))}
	baseToken := "base-secret"
	base := credentials.ProviderFunc(func(context.Context) (credentials.Credentials, error) {
		return credentials.Credentials{AccessToken: credentials.NewAccessToken(baseToken)}, nil
	})
	issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
	calls := 0
	issuer.EXPECT().IssueServiceAccountTokenV2(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, client.IssueServiceAccountTokenV2Request) (*client.IssueServiceAccountTokenV2Response, error) {
			calls++
			return impersonationTokenResponse(fmt.Sprintf("issued-%d", calls), nil), nil
		}).AnyTimes()
	p := credentials.NewServiceAccountImpersonateProvider(base, issuer,
		credentials.WithServiceAccountImpersonateProviderClock(cl),
		credentials.WithServiceAccountImpersonateProviderCache(cache))
	a := iam.ServiceAccount{Project: "project", Name: "a"}
	b := iam.ServiceAccount{Project: "project", Name: "b"}
	c := iam.ServiceAccount{Project: "project", Name: "c"}
	d := iam.ServiceAccount{Project: "project", Name: "d"}

	// Cache keys follow IAMImpersonateProvider: only the first hop depends on
	// the base token, next hops are keyed by the previous account.
	for _, tc := range []struct {
		base  string
		chain []iam.Impersonable
		token string
		calls int
	}{
		{base: "base-secret", chain: []iam.Impersonable{a, b, c}, token: "issued-3", calls: 3},
		{base: "base-secret", chain: []iam.Impersonable{a, b, c}, token: "issued-3", calls: 3},
		{base: "rotated-secret", chain: []iam.Impersonable{a, b, c}, token: "issued-3", calls: 4},
		{base: "base-secret", chain: []iam.Impersonable{a, b, c}, token: "issued-3", calls: 4},
		{base: "base-secret", chain: []iam.Impersonable{d, b, c}, token: "issued-3", calls: 6},
		{base: "base-secret", chain: []iam.Impersonable{d, c}, token: "issued-7", calls: 7},
	} {
		baseToken = tc.base
		got, err := p.Provide(iam.WithImpersonationChain(t.Context(), tc.chain...))
		require.NoError(t, err)
		require.Equal(t, tc.token, got.AccessToken.Value())
		require.Equal(t, tc.calls, calls)
	}
	for _, key := range cache.keys {
		require.NotContains(t, key, "secret")
	}

	// Invalidation must also remove first-hop tokens issued before the base token rotated.
	ctx := iam.WithImpersonationChain(t.Context(), a, b, c)
	require.NoError(t, p.InvalidateCredentials(ctx))
	for _, tc := range []struct {
		base  string
		calls int
	}{
		{base: "base-secret", calls: 3},
		{base: "rotated-secret", calls: 1},
	} {
		baseToken = tc.base
		before := calls
		_, err := p.Provide(ctx)
		require.NoError(t, err)
		require.Equal(t, before+tc.calls, calls)
	}
	// A chain with another first account keeps its own first hop.
	baseToken = "base-secret"
	before := calls
	_, err := p.Provide(iam.WithImpersonationChain(t.Context(), d, c))
	require.NoError(t, err)
	require.Equal(t, before, calls)
}

func TestServiceAccountImpersonateProvider_refresh(t *testing.T) {
	ctrl := gomock.NewController(t)
	cl := fakeclock.NewFake()
	expiresAt := cl.Now().Add(time.Hour)
	a := iam.ServiceAccount{Project: "project", Name: "a"}
	ctx := iam.WithServiceAccount(t.Context(), a)
	issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
	failure := errors.New("refresh failed")
	gomock.InOrder(
		issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).Return(impersonationTokenResponse("first", &expiresAt), nil),
		issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).Return(nil, failure).Times(2),
		issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).Return(impersonationTokenResponse("refreshed", nil), nil),
	)
	p := credentials.NewServiceAccountImpersonateProvider(
		credentials.StaticProvider(credentials.Credentials{AccessToken: credentials.NewAccessToken("base")}), issuer,
		credentials.WithServiceAccountImpersonateProviderClock(cl),
		credentials.WithServiceAccountImpersonateProviderCache(credentials.NewDumbCache(credentials.WithClockCache(cl))))
	want := credentials.Credentials{AccessToken: credentials.NewAccessToken("first"), ExpiresAt: expiresAt}
	for range 2 {
		got, err := p.Provide(ctx)
		require.NoError(t, err)
		requireCredentialsEqual(t, want, got)
	}

	cl.Advance(time.Hour - credentials.DefaultTokenExpirationDelta)
	got, err := p.Provide(ctx)
	require.NoError(t, err) // The cached token is still valid when refresh fails.
	requireCredentialsEqual(t, want, got)
	cl.Advance(credentials.DefaultTokenExpirationDelta)
	_, err = p.Provide(ctx)
	require.ErrorIs(t, err, failure)
	got, err = p.Provide(ctx)
	require.NoError(t, err)
	requireCredentialsEqual(t, credentials.Credentials{
		AccessToken: credentials.NewAccessToken("refreshed"), ExpiresAt: cl.Now().Add(credentials.DefaultTokenTTL),
	}, got)
}

func TestServiceAccountImpersonateProvider_noopCache(t *testing.T) {
	ctrl := gomock.NewController(t)
	a := iam.ServiceAccount{Project: "project", Name: "a"}
	ctx := iam.WithServiceAccount(t.Context(), a)
	issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
	issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).
		Return(impersonationTokenResponse("token", nil), nil).Times(2)
	p := credentials.NewServiceAccountImpersonateProvider(
		credentials.StaticProvider(credentials.Credentials{AccessToken: credentials.NewAccessToken("base")}), issuer,
		credentials.WithServiceAccountImpersonateProviderCache(credentials.NewNoopCache()))
	for range 2 {
		got, err := p.Provide(ctx)
		require.NoError(t, err)
		require.Equal(t, "token", got.AccessToken.Value())
	}
}

func TestServiceAccountImpersonateProvider_invalidationAndOwnership(t *testing.T) {
	ctrl := gomock.NewController(t)
	cl := fakeclock.NewFake()
	baseErr := errors.New("base invalidation failed")
	deleteErr := errors.New("cache deletion failed")
	closeErr := errors.New("base close failed")
	a := iam.ServiceAccount{Project: "project", Name: "a"}
	ctx := iam.WithServiceAccount(t.Context(), a)
	invalidator := mockcredentials.NewMockInvalidator(ctrl)
	invalidator.EXPECT().InvalidateCredentials(ctx).Return(baseErr).Times(2)
	closer := mockcredentials.NewMockCloser(ctrl)
	closer.EXPECT().Close(ctx).Return(closeErr)
	base := struct {
		credentials.Provider
		credentials.Invalidator
		credentials.Closer
	}{
		Provider:    credentials.StaticProvider(credentials.Credentials{AccessToken: credentials.NewAccessToken("base")}),
		Invalidator: invalidator,
		Closer:      closer,
	}
	issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
	issuer.EXPECT().IssueServiceAccountTokenV2(ctx, impersonationTokenRequest(a, "base")).Return(impersonationTokenResponse("token", nil), nil)
	cache := &impersonationCache{DumbCache: credentials.NewDumbCache(credentials.WithClockCache(cl)), deleteErr: deleteErr}
	p := credentials.NewServiceAccountImpersonateProvider(base, issuer,
		credentials.WithServiceAccountImpersonateProviderClock(cl),
		credentials.WithServiceAccountImpersonateProviderCache(cache))
	_, err := p.Provide(ctx)
	require.NoError(t, err)
	err = p.InvalidateCredentials(ctx)
	require.ErrorIs(t, err, baseErr)
	require.ErrorIs(t, err, deleteErr)
	require.False(t, cache.IsEmpty())

	cache.deleteErr = nil
	err = p.InvalidateCredentials(ctx)
	require.ErrorIs(t, err, baseErr)
	require.True(t, cache.IsEmpty(), "failed deletions must be retried even if base invalidation fails")
	require.ErrorIs(t, p.Close(ctx), closeErr)
	require.Zero(t, cache.closes, "the caller owns a supplied cache")
}

func TestServiceAccountImpersonateProvider_defaultCacheClose(t *testing.T) {
	defer goleak.VerifyNone(t)
	p := credentials.NewServiceAccountImpersonateProvider(credentials.AnonymousProvider(), nil)
	require.NoError(t, p.Close(t.Context()))
}

func TestServiceAccountImpersonateProvider_concurrentRefresh(t *testing.T) {
	defer goleak.VerifyNone(t)
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		cl := fakeclock.NewFake()
		ctx := iam.WithServiceAccount(t.Context(), iam.ServiceAccount{Project: "project", Name: "a"})
		release := make(chan struct{})
		issuer := mockclient.NewMockIssueServiceAccountToken(ctrl)
		expiresAt := cl.Now().Add(time.Hour)
		first := issuer.EXPECT().IssueServiceAccountTokenV2(ctx, gomock.Any()).Return(impersonationTokenResponse("first", &expiresAt), nil)
		issuer.EXPECT().IssueServiceAccountTokenV2(ctx, gomock.Any()).DoAndReturn(
			func(context.Context, client.IssueServiceAccountTokenV2Request) (*client.IssueServiceAccountTokenV2Response, error) {
				<-release
				return impersonationTokenResponse("token", nil), nil
			}).After(first)
		base := credentials.StaticProvider(credentials.Credentials{AccessToken: credentials.NewAccessToken("base")})
		p := credentials.NewServiceAccountImpersonateProvider(base, issuer,
			credentials.WithServiceAccountImpersonateProviderClock(cl),
			credentials.WithServiceAccountImpersonateProviderCache(credentials.NewDumbCache(credentials.WithClockCache(cl))))
		_, err := p.Provide(ctx)
		require.NoError(t, err)
		cl.Advance(time.Hour - credentials.DefaultTokenExpirationDelta)
		results := make([]struct {
			creds credentials.Credentials
			err   error
		}, 8)
		var wg sync.WaitGroup
		for i := range results {
			wg.Go(func() { results[i].creds, results[i].err = p.Provide(ctx) })
		}
		synctest.Wait() // All callers have reached the blocked request or singleflight.
		close(release)
		wg.Wait()
		for _, result := range results {
			require.NoError(t, result.err)
			require.Equal(t, "token", result.creds.AccessToken.Value())
		}
	})
}

func impersonationTokenRequest(account iam.ServiceAccount, token string) client.IssueServiceAccountTokenV2Request {
	return client.IssueServiceAccountTokenV2Request{
		Authorization: new(sensitive.New("Bearer " + token)), ServiceAccount: new(account.String()),
	}
}

func impersonationTokenResponse(token string, expiresAt *time.Time) *client.IssueServiceAccountTokenV2Response {
	return &client.IssueServiceAccountTokenV2Response{
		Code:        http.StatusOK,
		Response200: &model.SuccessTokenV2Response{AccessToken: sensitive.New(token), ExpirationTs: expiresAt},
	}
}

type impersonationCache struct {
	*credentials.DumbCache
	keys      []string
	deleteErr error
	closes    int
}

func (c *impersonationCache) Store(key string, value credentials.Credentials) error {
	c.keys = append(c.keys, key)
	return c.DumbCache.Store(key, value)
}

func (c *impersonationCache) Delete(key string) error {
	if c.deleteErr != nil {
		return c.deleteErr
	}
	return c.DumbCache.Delete(key)
}

func (c *impersonationCache) Close(context.Context) error {
	c.closes++
	return nil
}
