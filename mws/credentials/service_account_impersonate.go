package credentials

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"

	"go.mws.cloud/util-toolset/pkg/utils/consterr"
	"go.uber.org/zap"

	"go.mws.cloud/go-sdk/mws/iam"
	"go.mws.cloud/go-sdk/pkg/apimodels/sensitive"
	"go.mws.cloud/go-sdk/pkg/clock"
	"go.mws.cloud/go-sdk/service/iam/client"
)

const (
	errInvalidImpersonationSubject     = consterr.Error("invalid impersonation subject")
	errImpersonationWithoutCredentials = consterr.Error("service account impersonation requires non-anonymous base credentials")
)

// ServiceAccountImpersonateProvider issues tokens for public service accounts using base
// credentials. It supports a single account or a chain from the request context.
type ServiceAccountImpersonateProvider struct {
	*provider

	base        Provider
	tokenIssuer *client.IssueServiceAccountTokenSugared

	mu        sync.Mutex
	chainKeys map[string]map[string]struct{}
}

// NewServiceAccountImpersonateProvider creates a service account impersonation provider.
// Close releases the base provider and the intermediate cache created here.
func NewServiceAccountImpersonateProvider(
	base Provider,
	tokenIssuer client.IssueServiceAccountToken,
	opts ...ServiceAccountImpersonateProviderOption,
) *ServiceAccountImpersonateProvider {
	p := &ServiceAccountImpersonateProvider{
		provider:    newProvider(),
		base:        base,
		tokenIssuer: client.NewIssueServiceAccountTokenSugared(tokenIssuer),
		chainKeys:   make(map[string]map[string]struct{}),
	}
	for _, opt := range opts {
		opt(p)
	}
	p.logger = p.logger.Named("service_account_impersonate_provider")
	p.initCache()
	return p
}

// Provide impersonates the service account selected with iam.WithServiceAccount
// or every account in iam.WithImpersonationChain. Without a selected account it
// returns the base credentials. Other impersonation subjects and a selected
// account without a base token are rejected.
func (p *ServiceAccountImpersonateProvider) Provide(ctx context.Context) (Credentials, error) {
	accounts, err := serviceAccountImpersonationChain(ctx)
	if err != nil {
		return Credentials{}, err
	}
	creds, err := p.base.Provide(ctx)
	if err != nil {
		return Credentials{}, err
	}
	if len(accounts) > 0 && creds.AccessToken.Value() == "" {
		return Credentials{}, errImpersonationWithoutCredentials
	}

	tokenHash := fmt.Sprintf("%x", sha256.Sum256([]byte(creds.AccessToken.Value())))
	prev := tokenHash
	for i, account := range accounts {
		creds, err = p.issue(ctx, p.cacheKey(prev, account), account, creds.AccessToken)
		if err != nil {
			return Credentials{}, err
		}
		if i == 0 {
			p.storeSubjectKey(tokenHash, account)
		}
		prev = account
	}
	return creds, nil
}

// InvalidateCredentials invalidates the base credentials and cached tokens for
// the selected chain, including tokens issued before a base credentials refresh.
func (p *ServiceAccountImpersonateProvider) InvalidateCredentials(ctx context.Context) error {
	accounts, err := serviceAccountImpersonationChain(ctx)
	if err != nil {
		return err
	}
	if invalidator, ok := p.base.(Invalidator); ok {
		err = invalidator.InvalidateCredentials(ctx)
	}
	prev := ""
	for _, account := range accounts {
		err = errors.Join(err, p.invalidateSubjectKeys(prev, account))
		prev = account
	}
	return err
}

// Close closes the base provider and the intermediate cache owned by this provider.
func (p *ServiceAccountImpersonateProvider) Close(ctx context.Context) error {
	if base, ok := p.base.(Closer); ok {
		return errors.Join(base.Close(ctx), p.closeCache(ctx))
	}
	return p.closeCache(ctx)
}

// ServiceAccountImpersonateProviderOption configures a service account impersonation provider.
type ServiceAccountImpersonateProviderOption func(*ServiceAccountImpersonateProvider)

// WithServiceAccountImpersonateProviderClock sets the credentials expiration clock.
func WithServiceAccountImpersonateProviderClock(clock clock.Clock) ServiceAccountImpersonateProviderOption {
	return func(p *ServiceAccountImpersonateProvider) {
		p.clock = clock
	}
}

// WithServiceAccountImpersonateProviderLogger sets the provider logger.
func WithServiceAccountImpersonateProviderLogger(logger *zap.Logger) ServiceAccountImpersonateProviderOption {
	return func(p *ServiceAccountImpersonateProvider) {
		p.logger = logger
	}
}

// WithServiceAccountImpersonateProviderCache sets a caller-owned intermediate credentials
// cache. Keep it separate from the cache used by the base provider. Use NoopCache
// to disable intermediate credentials caching.
func WithServiceAccountImpersonateProviderCache(cache Cache) ServiceAccountImpersonateProviderOption {
	return func(p *ServiceAccountImpersonateProvider) {
		p.cache = cache
	}
}

func (p *ServiceAccountImpersonateProvider) issue(
	ctx context.Context,
	key string,
	serviceAccount string,
	accessToken AccessToken,
) (Credentials, error) {
	return p.do(key, func() (Credentials, error) {
		authorization := sensitive.New("Bearer " + accessToken.Value())
		token, err := p.tokenIssuer.IssueServiceAccountTokenV2(ctx, client.IssueServiceAccountTokenV2Request{
			Authorization:  &authorization,
			ServiceAccount: &serviceAccount,
		})
		if err != nil {
			return Credentials{}, fmt.Errorf("issue token for service account %q: %w", serviceAccount, err)
		}
		return Credentials{
			AccessToken: NewAccessToken(token.GetAccessToken().Value()),
			ExpiresAt:   token.GetExpirationTsOr(p.clock.Now().Add(DefaultTokenTTL)),
		}, nil
	})
}

// Cache keys follow IAMImpersonateProvider: the first hop is keyed by the base
// token hash, each next hop by the previous account.
func (p *ServiceAccountImpersonateProvider) storeSubjectKey(hash, subject string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.chainKeys[subject] == nil {
		p.chainKeys[subject] = make(map[string]struct{})
	}
	p.chainKeys[subject][p.cacheKey(hash, subject)] = struct{}{}
}

func (p *ServiceAccountImpersonateProvider) invalidateSubjectKeys(prev, cur string) error {
	if prev != "" {
		return p.invalidateCredentials(p.cacheKey(prev, cur))
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	for key := range p.chainKeys[cur] {
		if err := p.invalidateCredentials(key); err != nil {
			return err
		}
	}
	delete(p.chainKeys, cur)
	return nil
}

func (p *ServiceAccountImpersonateProvider) cacheKey(prev, cur string) string {
	if prev == "" {
		return cur
	}
	return prev + ">" + cur
}

// serviceAccountImpersonationChain returns the names of service accounts to
// impersonate. Other chain subjects are rejected instead of being skipped, so
// the provider used with private subjects does not silently return credentials
// for another identity.
func serviceAccountImpersonationChain(ctx context.Context) ([]string, error) {
	chain, ok := iam.ImpersonationChainFromContext(ctx)
	if !ok {
		if account, hasAccount := iam.ServiceAccountFromContext(ctx); hasAccount {
			chain = []iam.Impersonable{account}
		}
	}
	accounts := make([]string, 0, len(chain))
	for i, subject := range chain {
		account, isAccount := subject.(iam.ServiceAccount)
		if !isAccount {
			return nil, fmt.Errorf("%w %d: %T is not a service account", errInvalidImpersonationSubject, i+1, subject)
		}
		if account.Project == "" || account.Name == "" {
			return nil, fmt.Errorf("%w %d: incomplete service account", errInvalidImpersonationSubject, i+1)
		}
		accounts = append(accounts, account.String())
	}
	return accounts, nil
}
