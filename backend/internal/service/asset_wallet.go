package service

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
)

func assetWalletFailure(code, message string, status int) *sup3.APIError {
	return &sup3.APIError{Code: code, Message: message, HTTPStatus: status, Retryable: status == 429 || status == 503}
}

func (s *GatewayService) validateAssetWalletKey(key *APIKey, provider string) error {
	if s == nil || s.cfg == nil {
		return assetWalletFailure("asset_billing_unavailable", "asset wallet billing is not configured", http.StatusServiceUnavailable)
	}
	if s.cfg.RunMode == config.RunModeSimple {
		return assetWalletFailure("asset_wallet_mode_unsupported", "asset wallet billing requires standard mode", http.StatusForbidden)
	}
	if key == nil || key.ID <= 0 || key.UserID <= 0 || key.User == nil || key.User.ID != key.UserID || key.GroupID == nil || key.Group == nil || key.Group.ID != *key.GroupID || *key.GroupID <= 0 {
		return assetWalletFailure("asset_billing_identity_required", "asset wallet billing requires a user and bound group", http.StatusForbidden)
	}
	if !IsAssetPlatform(provider) || (key.Group.Platform != provider && key.Group.Platform != PlatformComposite) {
		return assetWalletFailure("asset_group_denied", "API key group does not allow this asset provider", http.StatusForbidden)
	}
	if key.Group.SubscriptionType != SubscriptionTypeStandard || !key.Group.IsActive() || !key.User.IsActive() {
		return assetWalletFailure("asset_wallet_mode_unsupported", "asset wallet billing requires an active balance group and user", http.StatusForbidden)
	}
	return nil
}

// AssetWalletQuote reuses the LLM price resolver, but only explicit per-request
// group/channel prices are sales prices. Supplier credits are not wallet prices.
func (s *GatewayService) AssetWalletQuote(ctx context.Context, key *APIKey, request sup3.Request, upstreamModel string) (*sup3.Billing, error) {
	if err := s.validateAssetWalletKey(key, request.Provider); err != nil {
		return nil, err
	}
	if s.resolver == nil || s.billingService == nil {
		return nil, assetWalletFailure("asset_billing_unavailable", "asset wallet pricing is not configured", http.StatusServiceUnavailable)
	}
	if request.Operation == "" {
		return nil, assetWalletFailure("invalid_request", "asset operation is required", http.StatusBadRequest)
	}
	model := strings.TrimSpace(upstreamModel)
	if model == "" {
		model = request.Provider + "/" + request.Operation
	}
	// Pin the real asset platform even when a composite/forced LLM context exists.
	ctx = context.WithValue(ctx, ctxkey.ForcePlatform, request.Provider)
	resolved := s.resolver.Resolve(ctx, PricingInput{Model: model, GroupID: key.GroupID, Group: key.Group})
	if resolved == nil || resolved.Mode != BillingModePerRequest || (resolved.Source != PricingSourceGroup && resolved.Source != PricingSourceChannel) {
		return nil, assetWalletFailure("asset_price_unavailable", "configure an explicit per-request group or channel price for this asset model", http.StatusServiceUnavailable)
	}
	unitPrice := resolved.DefaultPerRequestPrice
	matched := false
	for _, tier := range resolved.RequestTiers {
		if tier.TierLabel != request.Operation {
			continue
		}
		if matched || tier.PerRequestPrice == nil {
			return nil, assetWalletFailure("asset_price_unavailable", "asset operation price is ambiguous or missing", http.StatusServiceUnavailable)
		}
		matched = true
		unitPrice = *tier.PerRequestPrice
	}
	multiplier := s.getUserGroupRateMultiplier(ctx, key.UserID, *key.GroupID, key.Group.RateMultiplier)
	if !assetWalletPositive(unitPrice) || !assetWalletPositive(multiplier) {
		return nil, assetWalletFailure("asset_price_unavailable", "asset wallet price and rate multiplier must be positive finite values", http.StatusServiceUnavailable)
	}
	// CalculateCostUnified normally falls back to context-token tiers when an
	// operation is absent. Remove tiers after choosing the exact operation/default
	// so an unrelated image/rig/context tier can never supply the sale price.
	selected := *resolved
	selected.RequestTiers = nil
	selected.DefaultPerRequestPrice = unitPrice
	cost, err := s.billingService.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: model, GroupID: key.GroupID, Group: key.Group,
		RequestCount: 1, SizeTier: request.Operation, RateMultiplier: multiplier,
		Resolver: s.resolver, Resolved: &selected,
	})
	if err != nil || cost == nil {
		return nil, assetWalletFailure("asset_price_unavailable", "cannot calculate the configured asset wallet price", http.StatusServiceUnavailable)
	}
	base, reserved := QuantizeUsageBillingAmount(cost.TotalCost), QuantizeUsageBillingAmount(cost.ActualCost)
	if !assetWalletPositive(base) || !assetWalletPositive(reserved) || base >= 1e12 || reserved >= 1e12 {
		return nil, assetWalletFailure("asset_price_unavailable", "asset price is outside the supported wallet precision or range", http.StatusServiceUnavailable)
	}
	return &sup3.Billing{Unit: "USD", Status: "estimate", Reserved: reserved,
		BillingTerms: sup3.BillingTerms{GroupID: *key.GroupID, BaseCost: base, RateMultiplier: multiplier}}, nil
}

func assetWalletPositive(amount float64) bool {
	return amount > 0 && !math.IsNaN(amount) && !math.IsInf(amount, 0)
}

// AssetWalletCheck is called once for a newly reserved job. Quotes and persisted
// idempotent replays must not consume the shared RPM counters.
func (s *GatewayService) AssetWalletCheck(ctx context.Context, key *APIKey, provider string) error {
	if err := s.validateAssetWalletKey(key, provider); err != nil {
		return err
	}
	if key.IsQuotaExhausted() || key.Status == StatusAPIKeyQuotaExhausted {
		return assetWalletFailure("api_key_quota_exhausted", "API key quota is exhausted", http.StatusPaymentRequired)
	}
	if !key.IsActive() || key.IsExpired() {
		return assetWalletFailure("api_key_inactive", "API key is inactive or expired", http.StatusForbidden)
	}
	if s.billingCacheService == nil {
		return assetWalletFailure("asset_billing_unavailable", "asset billing eligibility service is unavailable", http.StatusServiceUnavailable)
	}
	if key.HasRateLimits() {
		// Reuse the DB-authoritative window check. The ordinary cached check may
		// fail open on a cache/loader error, which is unsuitable before a hold.
		if err := s.billingCacheService.checkSimpleModeAPIKeyRateLimits(ctx, key); err != nil {
			return assetWalletEligibilityError(err)
		}
	}
	// Tripo/Meshy are absent from AllowedQuotaPlatforms. Do not charge their usage
	// against a composite group's unrelated LLM platform quota.
	if err := s.billingCacheService.CheckBillingEligibility(ctx, key.User, key, key.Group, nil, ""); err != nil {
		return assetWalletEligibilityError(err)
	}
	return nil
}

func assetWalletEligibilityError(err error) *sup3.APIError {
	status := infraerrors.Code(err)
	if errors.Is(err, ErrInsufficientBalance) {
		status = http.StatusPaymentRequired
	}
	if status < 400 || status > 599 {
		status = http.StatusServiceUnavailable
	}
	code := strings.ToLower(infraerrors.Reason(err))
	if code == "" {
		code = "asset_billing_unavailable"
	}
	message := infraerrors.Message(err)
	if status >= 500 {
		message = "asset billing eligibility service is unavailable"
	}
	return assetWalletFailure(code, message, status)
}

// AssetWalletCommitted only invalidates caches after the durable transaction.
// That transaction already updated money, key windows, quotas and usage_logs;
// invoking the LLM deduction/window update queues here would charge twice.
// The route also invalidates API-key auth snapshots by owner after this hook.
func (s *GatewayService) AssetWalletCommitted(ctx context.Context, job *sup3.Job) {
	if s == nil || job == nil || job.Billing == nil {
		return
	}
	status := job.Billing.Status
	if status != "held" && status != "settled" && status != "refunded" {
		return
	}
	ctx, cancel := detachedBillingContext(ctx)
	defer cancel()
	if s.billingCacheService != nil {
		_ = s.billingCacheService.InvalidateUserBalance(ctx, job.OwnerID)
		if status != "held" {
			_ = s.billingCacheService.InvalidateAPIKeyRateLimit(ctx, job.KeyID)
		}
	}
	if status != "held" && job.Billing.AccountID > 0 && s.deferredService != nil {
		s.deferredService.ScheduleLastUsedUpdate(job.Billing.AccountID)
	}
}
