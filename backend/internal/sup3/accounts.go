package sup3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// ProviderResolver selects a managed account when binding is empty, otherwise
// resolves exactly the original account and credential revision. Never fail over
// a submitted task to another upstream account.
type ProviderResolver func(context.Context, string, string) (Provider, string, error)

func CredentialFingerprint(key string) string {
	digest := sha256.Sum256([]byte(key))
	return hex.EncodeToString(digest[:])
}

func AccountBinding(id int64, key string) string {
	return strconv.FormatInt(id, 10) + ":" + CredentialFingerprint(key)
}

func (e *Engine) resolve(ctx context.Context, provider, binding string) (Provider, string, error) {
	if e.ResolveProvider != nil {
		return e.ResolveProvider(ctx, provider, binding)
	}
	p := e.Providers[provider]
	if p == nil || !p.Capability().Available {
		return nil, "", &APIError{Code: "provider_not_configured", Message: "no available upstream account", HTTPStatus: 503}
	}
	if remote, ok := p.(*RemoteProvider); ok {
		return p, CredentialFingerprint(remote.Key), nil
	}
	return p, binding, nil
}

func (e *Engine) jobProvider(ctx context.Context, j *Job) (Provider, error) {
	if e.ResolveProvider != nil && j.AccountBinding == "" {
		return nil, &APIError{Code: "legacy_account_unbound", Message: "legacy task requires upstream account reconciliation", HTTPStatus: 409}
	}
	p, _, err := e.resolve(ctx, j.Request.Provider, j.AccountBinding)
	return p, err
}

func (e *Engine) jobReadProvider(ctx context.Context, j *Job) (Provider, error) {
	routing := RoutingFromContext(ctx)
	routing.ReadOnly = len(j.Steps) > 0
	return e.jobProvider(WithWallet(ctx, routing), j)
}

// Routing context is attached only by the authenticated gateway, never decoded
// from client JSON. Workers use their persisted account binding instead.
type routingKey struct{}
type Routing struct {
	// AccountLoads is set for new, unbound wallet jobs only. The reservation
	// transaction is authoritative if simultaneous requests race.
	AccountLoads func(context.Context, []int64) (map[int64]int, error)
	GroupID      int64
	Model        string
	// ReadOnly permits polling a bound task after its account quota is exhausted.
	ReadOnly bool
	Quote    func(context.Context, Request, string) (*Billing, error)
	Check    func(context.Context, string) error
}

func WithRouting(ctx context.Context, groupID int64) context.Context {
	return context.WithValue(ctx, routingKey{}, Routing{GroupID: groupID})
}
func WithWallet(ctx context.Context, routing Routing) context.Context {
	return context.WithValue(ctx, routingKey{}, routing)
}
func RoutingFromContext(ctx context.Context) Routing {
	value, _ := ctx.Value(routingKey{}).(Routing)
	return value
}
func withModel(ctx context.Context, model string) context.Context {
	routing := RoutingFromContext(ctx)
	routing.Model = model
	return context.WithValue(ctx, routingKey{}, routing)
}

func (e *Engine) prepareAccount(ctx context.Context, r *Request, binding string) (Price, string, string, *Billing, error) {
	if _, ok := e.Providers[r.Provider]; !ok {
		return Price{}, "", "", nil, invalid("unknown provider")
	}
	if err := normalizeContract(r); err != nil {
		return Price{}, "", "", nil, err
	}
	if remote, ok := e.Providers[r.Provider].(*RemoteProvider); ok && r.Model == "" {
		r.Model = remote.DefaultModel(r.Operation)
	}
	model := r.Model

	provider, binding, err := e.resolve(withModel(ctx, model), r.Provider, binding)
	if err != nil {
		return Price{}, "", "", nil, err
	}
	upstream := *r
	if remote, ok := provider.(*RemoteProvider); ok && remote.ResolveModel != nil && upstream.Model != "" {
		upstream.Model = remote.ResolveModel(upstream.Model)
	}
	price, err := e.Prepare(&upstream)
	if err != nil {
		return Price{}, "", "", nil, err
	}
	publicModel := r.Model
	if publicModel == "" {
		publicModel = upstream.Model
	}
	*r = upstream
	r.Model = publicModel
	var billing *Billing
	if e.Wallet {
		quote := RoutingFromContext(ctx).Quote
		id, _, managed := strings.Cut(binding, ":")
		accountID, parseErr := strconv.ParseInt(id, 10, 64)
		if !managed || parseErr != nil || accountID <= 0 || quote == nil {
			return Price{}, "", "", nil, walletUnavailable()
		}
		billing, err = quote(ctx, *r, upstream.Model)
		if err != nil {
			return Price{}, "", "", nil, err
		}
		if billing == nil || billing.Reserved <= 0 || billing.GroupID != RoutingFromContext(ctx).GroupID {
			return Price{}, "", "", nil, walletUnavailable()
		}
		billing.AccountID = accountID
		billing.AccountRateMultiplier = 1
		if remote, ok := provider.(*RemoteProvider); ok {
			billing.AccountRateMultiplier = remote.AccountRateMultiplier
		}
		billing.ProviderUnitUSD = e.ProviderUnitUSD[r.Provider]
	}
	return price, binding, upstream.Model, billing, nil
}
