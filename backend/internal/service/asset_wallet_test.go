package service

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/stretchr/testify/require"
)

func newAssetWalletTestService() (*GatewayService, *APIKey) {
	group := &Group{ID: 7, Platform: "meshy", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 2}
	group.ModelPricing = []ChannelModelPricing{{Models: []string{"meshy-7.5"}, BillingMode: BillingModePerRequest, PerRequestPrice: assetWalletTestFloat(0.4)}}
	key := &APIKey{ID: 3, UserID: 2, Status: StatusAPIKeyActive, GroupID: &group.ID, Group: group, User: &User{ID: 2, Status: StatusActive}}
	billing := &BillingService{fallbackPrices: map[string]*ModelPricing{}}
	return &GatewayService{cfg: &config.Config{RunMode: config.RunModeStandard}, billingService: billing, resolver: NewModelPricingResolver(nil, billing)}, key
}

func assetWalletTestFloat(value float64) *float64 { return &value }

func TestAssetWalletQuoteUsesResolvedModelAndUserGroupRate(t *testing.T) {
	svc, key := newAssetWalletTestService()
	svc.userGroupRateRepo = &userGroupRateResolverRepoStub{rate: assetWalletTestFloat(0.333333333)}
	request := sup3.Request{Provider: "meshy", Operation: "text_to_3d", Model: "public-alias"}
	quote, err := svc.AssetWalletQuote(context.Background(), key, request, "meshy-7.5")
	require.NoError(t, err)
	require.Equal(t, "USD", quote.Unit)
	require.Equal(t, "estimate", quote.Status)
	require.Equal(t, QuantizeUsageBillingAmount(0.4*0.333333333), quote.Reserved)
	require.Equal(t, 0.4, quote.BaseCost)
	require.Equal(t, 0.333333333, quote.RateMultiplier)
	require.Equal(t, int64(7), quote.GroupID)
	_, err = svc.AssetWalletQuote(context.Background(), key, request, "not-priced")
	require.Error(t, err, "never fall back from the resolved upstream model to a priced public alias")
	key.Group.ModelPricing[0].Models = []string{"meshy/rig"}
	quote, err = svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "rig"}, "")
	require.NoError(t, err)
	require.Equal(t, 0.4, quote.BaseCost)
}

func TestAssetWalletQuoteNeverFallsBackToUnrelatedTier(t *testing.T) {
	for _, tc := range []struct {
		name         string
		defaultPrice *float64
		tiers        []PricingInterval
		want         float64
		bad          bool
	}{
		{"exact operation", assetWalletTestFloat(1), []PricingInterval{{TierLabel: "rig", PerRequestPrice: assetWalletTestFloat(99)}, {TierLabel: "text_to_3d", PerRequestPrice: assetWalletTestFloat(0.2)}}, 0.2, false},
		{"default ignores another operation", assetWalletTestFloat(0.3), []PricingInterval{{TierLabel: "rig", MinTokens: 0, PerRequestPrice: assetWalletTestFloat(99)}}, 0.3, false},
		{"another operation is not a default", nil, []PricingInterval{{TierLabel: "rig", PerRequestPrice: assetWalletTestFloat(99)}}, 0, true},
		{"context tier is not a default", nil, []PricingInterval{{MinTokens: 0, PerRequestPrice: assetWalletTestFloat(99)}}, 0, true},
		{"explicit zero tier cannot fall through", assetWalletTestFloat(0.3), []PricingInterval{{TierLabel: "text_to_3d", PerRequestPrice: assetWalletTestFloat(0)}}, 0, true},
		{"duplicate operation", assetWalletTestFloat(0.3), []PricingInterval{{TierLabel: "text_to_3d", PerRequestPrice: assetWalletTestFloat(0.2)}, {TierLabel: "text_to_3d", PerRequestPrice: assetWalletTestFloat(0.4)}}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, key := newAssetWalletTestService()
			key.Group.ModelPricing[0].PerRequestPrice = tc.defaultPrice
			key.Group.ModelPricing[0].Intervals = tc.tiers
			quote, err := svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
			if tc.bad {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, quote.BaseCost)
			require.Equal(t, tc.want*2, quote.Reserved)
		})
	}
}

func TestAssetWalletQuoteRequiresExplicitFinitePerRequestPrice(t *testing.T) {
	for _, value := range []float64{0, -1, math.NaN(), math.Inf(1), 1e-10, 1e12} {
		svc, key := newAssetWalletTestService()
		key.Group.ModelPricing[0].PerRequestPrice = &value
		_, err := svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
		require.Error(t, err, "invalid price %v", value)
	}
	for _, mode := range []BillingMode{BillingModeToken, BillingModeImage, BillingModeVideo} {
		svc, key := newAssetWalletTestService()
		key.Group.ModelPricing[0].BillingMode = mode
		_, err := svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
		require.Error(t, err)
	}
	svc, key := newAssetWalletTestService()
	key.Group.RateMultiplier = 0
	_, err := svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
	require.Error(t, err)
}

func TestAssetWalletQuoteReusesChannelPriceAndPinsProvider(t *testing.T) {
	svc, key := newAssetWalletTestService()
	key.Group.ModelPricing = nil
	channel := Channel{ID: 1, Status: StatusActive, GroupIDs: []int64{key.Group.ID}, ModelPricing: []ChannelModelPricing{
		{Platform: "meshy", Models: []string{"meshy-7.5"}, BillingMode: BillingModePerRequest, PerRequestPrice: assetWalletTestFloat(0.6)},
		{Platform: PlatformOpenAI, Models: []string{"meshy-7.5"}, BillingMode: BillingModePerRequest, PerRequestPrice: assetWalletTestFloat(999)},
	}}
	channels := NewChannelService(nil, nil, nil, nil, nil)
	svc.resolver = NewModelPricingResolver(channels, svc.billingService)
	ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformOpenAI)
	for _, platform := range []string{"meshy", PlatformComposite} {
		key.Group.Platform = platform
		channels.cache.Store(populateChannelCache([]Channel{channel}, map[int64]string{key.Group.ID: platform}))
		quote, err := svc.AssetWalletQuote(ctx, key, sup3.Request{Provider: "meshy", Operation: "image_to_3d"}, "meshy-7.5")
		require.NoError(t, err)
		require.Equal(t, 0.6, quote.BaseCost)
		require.Equal(t, 1.2, quote.Reserved)
	}
}

type assetWalletCache struct {
	BillingCache
	balance                                                               float64
	balanceErr                                                            error
	balanceReads, balanceInvalidations, windowInvalidations, moneyUpdates int
	window                                                                *APIKeyRateLimitCacheData
}

func (c *assetWalletCache) GetUserBalance(context.Context, int64) (float64, error) {
	c.balanceReads++
	return c.balance, c.balanceErr
}
func (c *assetWalletCache) InvalidateUserBalance(context.Context, int64) error {
	c.balanceInvalidations++
	return nil
}
func (c *assetWalletCache) InvalidateAPIKeyRateLimit(context.Context, int64) error {
	c.windowInvalidations++
	return nil
}
func (c *assetWalletCache) DeductUserBalance(context.Context, int64, float64) error {
	c.moneyUpdates++
	return nil
}
func (c *assetWalletCache) UpdateAPIKeyRateLimitUsage(context.Context, int64, float64) error {
	c.moneyUpdates++
	return nil
}
func (c *assetWalletCache) GetAPIKeyRateLimit(context.Context, int64) (*APIKeyRateLimitCacheData, error) {
	return c.window, nil
}

type assetWalletRPM struct {
	UserRPMCache
	count int
}

func (c *assetWalletRPM) IncrementUserRPM(context.Context, int64) (int, error) {
	c.count++
	return c.count, nil
}

type assetWalletWindowLoader struct {
	data *APIKeyRateLimitData
	err  error
}

func (l *assetWalletWindowLoader) GetRateLimitData(context.Context, int64) (*APIKeyRateLimitData, error) {
	return l.data, l.err
}

func TestAssetWalletCheckAndQuoteUseDifferentEligibilityPaths(t *testing.T) {
	svc, key := newAssetWalletTestService()
	cache, rpm := &assetWalletCache{balance: 10}, &assetWalletRPM{}
	svc.billingCacheService = &BillingCacheService{cache: cache, cfg: svc.cfg, userRPMCache: rpm}
	key.User.RPMLimit = 1
	_, err := svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
	require.NoError(t, err)
	require.Zero(t, cache.balanceReads)
	require.Zero(t, rpm.count)
	require.NoError(t, svc.AssetWalletCheck(context.Background(), key, "meshy"))
	err = svc.AssetWalletCheck(context.Background(), key, "meshy")
	require.Equal(t, 429, err.(*sup3.APIError).HTTPStatus)
	key.Quota, key.QuotaUsed = 1, 1
	err = svc.AssetWalletCheck(context.Background(), key, "meshy")
	require.Equal(t, 402, err.(*sup3.APIError).HTTPStatus)
	require.Equal(t, 2, rpm.count, "rejected quota must not consume RPM")
	key.Quota = 0
	cache.balance = 0
	err = svc.AssetWalletCheck(context.Background(), key, "meshy")
	require.Equal(t, 402, err.(*sup3.APIError).HTTPStatus)
}

func TestAssetWalletChecksKeyWindowsFromDBAndFailsClosed(t *testing.T) {
	svc, key := newAssetWalletTestService()
	now := time.Now()
	cache := &assetWalletCache{balance: 10, window: &APIKeyRateLimitCacheData{Window5h: now.Unix(), Window1d: now.Unix(), Window7d: now.Unix()}}
	loader := &assetWalletWindowLoader{data: &APIKeyRateLimitData{Usage5h: 1, Window5hStart: &now}}
	svc.billingCacheService = &BillingCacheService{cache: cache, cfg: svc.cfg, apiKeyRateLimitLoader: loader}
	key.RateLimit5h = 1
	err := svc.AssetWalletCheck(context.Background(), key, "meshy")
	require.Equal(t, 429, err.(*sup3.APIError).HTTPStatus, "stale cache must not override exhausted DB window")
	loader.err = errors.New("database unavailable")
	err = svc.AssetWalletCheck(context.Background(), key, "meshy")
	require.Equal(t, 503, err.(*sup3.APIError).HTTPStatus)
	require.NotContains(t, err.Error(), "database unavailable")
	loader.err, loader.data.Usage5h = nil, 0
	require.NoError(t, svc.AssetWalletCheck(context.Background(), key, "meshy"))
}

func TestAssetWalletRejectsUnsupportedBillingContexts(t *testing.T) {
	for _, mutate := range []func(*GatewayService, *APIKey){
		func(s *GatewayService, _ *APIKey) { s.cfg.RunMode = config.RunModeSimple },
		func(_ *GatewayService, key *APIKey) { key.Group.SubscriptionType = SubscriptionTypeSubscription },
		func(_ *GatewayService, key *APIKey) { key.Group.Status = "inactive" },
		func(_ *GatewayService, key *APIKey) { key.Group.Platform = PlatformOpenAI },
		func(_ *GatewayService, key *APIKey) { key.User.ID++ },
	} {
		svc, key := newAssetWalletTestService()
		mutate(svc, key)
		_, err := svc.AssetWalletQuote(context.Background(), key, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
		require.Error(t, err)
		require.Error(t, svc.AssetWalletCheck(context.Background(), key, "meshy"))
	}
}

func TestAssetWalletCommittedOnlyInvalidatesCommittedCaches(t *testing.T) {
	svc, _ := newAssetWalletTestService()
	cache := &assetWalletCache{}
	svc.billingCacheService = &BillingCacheService{cache: cache, cfg: svc.cfg}
	svc.deferredService = &DeferredService{}
	job := &sup3.Job{OwnerID: 2, KeyID: 3, Billing: &sup3.Billing{Status: "held", Reserved: 0.8, BillingTerms: sup3.BillingTerms{AccountID: 4}}}
	svc.AssetWalletCommitted(context.Background(), job)
	require.Equal(t, 1, cache.balanceInvalidations)
	require.Zero(t, cache.windowInvalidations)
	_, used := svc.deferredService.lastUsedUpdates.Load(int64(4))
	require.False(t, used)
	for _, status := range []string{"settled", "settled", "refunded"} {
		job.Billing.Status = status
		svc.AssetWalletCommitted(context.Background(), job)
	}
	require.Equal(t, 4, cache.balanceInvalidations)
	require.Equal(t, 3, cache.windowInvalidations)
	require.Zero(t, cache.moneyUpdates, "transaction hook must never deduct or add key-window usage again")
	_, used = svc.deferredService.lastUsedUpdates.Load(int64(4))
	require.True(t, used)
	job.Billing.Status = "estimate"
	svc.AssetWalletCommitted(context.Background(), job)
	require.Equal(t, 4, cache.balanceInvalidations)
}
