package service

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/stretchr/testify/require"
)

type assetAccountAdmin struct {
	AdminService
	accounts []Account
	group    *Group
}

func (a *assetAccountAdmin) ListAccountsForSchedulerScoreFilter(context.Context, string, string, string, string, int64, string) ([]Account, error) {
	return append([]Account(nil), a.accounts...), nil
}

func (a *assetAccountAdmin) GetGroup(context.Context, int64) (*Group, error) {
	if a.group != nil {
		return a.group, nil
	}
	return &Group{ID: 7, Platform: "meshy", Status: StatusActive}, nil
}

func TestAssetWalletSpareCapacityPreservesModelAndBinding(t *testing.T) {
	a := &assetAccountAdmin{}
	for i, model := range []string{"meshy-6", "meshy-7.5", "meshy-6"} {
		a.accounts = append(a.accounts, Account{
			ID: int64(i + 1), GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": "test", "model_mapping": map[string]any{"fast": model}},
		})
	}
	loads := map[int64]int{1: 1}
	ctx := sup3.WithWallet(context.Background(), sup3.Routing{GroupID: 7, Model: "fast",
		AccountLoads: func(context.Context, []int64) (map[int64]int, error) { return loads, nil },
	})
	_, binding, err := ResolveAssetAccount(ctx, a, "meshy", "")
	require.NoError(t, err)
	require.Equal(t, sup3.AccountBinding(3, "test"), binding)
	loads[3] = 1
	_, _, err = ResolveAssetAccount(ctx, a, "meshy", "")
	require.ErrorContains(t, err, "asset_concurrency_limit")
	_, bound, err := ResolveAssetAccount(ctx, a, "meshy", binding)
	require.NoError(t, err)
	require.Equal(t, binding, bound)
}

func TestAssetAccountSelectionAndCredentialPinning(t *testing.T) {
	a := &assetAccountAdmin{accounts: []Account{
		{ID: 1, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: 10, Credentials: map[string]any{"api_key": "first"}},
		{ID: 2, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: 20, Credentials: map[string]any{"api_key": "second"}},
	}}
	ctx := sup3.WithRouting(context.Background(), 7)
	p, binding, err := ResolveAssetAccount(ctx, a, "meshy", "")
	require.NoError(t, err)
	require.Equal(t, "first", p.(*sup3.RemoteProvider).Key)
	a.accounts[1].Priority = 0
	p, _, err = ResolveAssetAccount(ctx, a, "meshy", binding)
	require.NoError(t, err)
	require.Equal(t, "first", p.(*sup3.RemoteProvider).Key)
	a.accounts[0].Status = "inactive"
	_, _, err = ResolveAssetAccount(ctx, a, "meshy", binding)
	require.Error(t, err, "disabled tasks must not fail over")
	a.accounts[0].Status = StatusActive
	a.accounts[0].Credentials["api_key"] = "rotated"
	_, _, err = ResolveAssetAccount(ctx, a, "meshy", binding)
	require.Error(t, err, "credential replacement must not redirect old tasks")
	a.accounts[0].Schedulable = false
	expired := time.Now().Add(-time.Hour)
	a.accounts[1].ExpiresAt = &expired
	a.accounts[1].AutoPauseOnExpired = true
	_, _, err = ResolveAssetAccount(ctx, a, "meshy", "")
	require.Error(t, err)
}

func TestAssetAccountValidation(t *testing.T) {
	for _, platform := range []string{"tripo", "meshy"} {
		a := &Account{Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "upstream-secret"}}
		require.NoError(t, ValidateAssetAccount(a))
		a.Type = AccountTypeOAuth
		require.Error(t, ValidateAssetAccount(a))
		a.Type = AccountTypeAPIKey
		a.Credentials["base_url"] = "https://attacker.example"
		require.Error(t, ValidateAssetAccount(a))
		delete(a.Credentials, "base_url")
		a.Credentials["api_key"] = ""
		require.Error(t, ValidateAssetAccount(a))
	}
}

func TestAssetAccountCostMultiplier(t *testing.T) {
	for _, rate := range []float64{0, 0.5, 2, -1} {
		account := Account{ID: 1, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, RateMultiplier: &rate, Credentials: map[string]any{"api_key": "private-test-key"}}
		admin := &assetAccountAdmin{accounts: []Account{account}}
		provider, _, err := ResolveAssetAccount(sup3.WithRouting(context.Background(), 7), admin, "meshy", "")
		require.NoError(t, err)
		require.Equal(t, account.BillingRateMultiplier(), provider.(*sup3.RemoteProvider).AccountRateMultiplier)
	}
}

func TestAssetAccountReadOnlyQuotaExhaustion(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	for _, extra := range []map[string]any{
		{"quota_limit": 1.0, "quota_used": 1.0},
		{"quota_daily_limit": 1.0, "quota_daily_used": 1.0, "quota_daily_start": now},
		{"quota_weekly_limit": 1.0, "quota_weekly_used": 1.0, "quota_weekly_start": now},
	} {
		account := Account{ID: 1, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"api_key": "test-only"}, Extra: extra}
		admin := &assetAccountAdmin{accounts: []Account{account}}
		binding := sup3.AccountBinding(account.ID, "test-only")
		ctx := sup3.WithRouting(context.Background(), 7)
		_, _, err := ResolveAssetAccount(ctx, admin, "meshy", binding)
		require.Error(t, err, "a bound account must still reject new consumption")
		readCtx := sup3.WithWallet(ctx, sup3.Routing{GroupID: 7, ReadOnly: true})
		_, _, err = ResolveAssetAccount(readCtx, admin, "meshy", "")
		require.Error(t, err, "read access must not select an exhausted account for a new task")
		_, resolved, err := ResolveAssetAccount(readCtx, admin, "meshy", binding)
		require.NoError(t, err)
		require.Equal(t, binding, resolved)
		require.False(t, account.IsSchedulable(), "ordinary scheduling must still enforce quota")
	}

	for name, block := range map[string]func(*Account){
		"disabled":      func(a *Account) { a.Status = "inactive" },
		"unschedulable": func(a *Account) { a.Schedulable = false },
		"expired": func(a *Account) {
			past := time.Now().Add(-time.Hour)
			a.ExpiresAt, a.AutoPauseOnExpired = &past, true
		},
		"overload": func(a *Account) { future := time.Now().Add(time.Hour); a.OverloadUntil = &future },
		"rate limit": func(a *Account) {
			future := time.Now().Add(time.Hour)
			a.RateLimitResetAt = &future
		},
		"cooldown": func(a *Account) {
			future := time.Now().Add(time.Hour)
			a.TempUnschedulableUntil = &future
		},
		"credential rotated": func(a *Account) { a.Credentials["api_key"] = "replacement-test-only" },
	} {
		t.Run(name, func(t *testing.T) {
			account := Account{ID: 1, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"api_key": "test-only"}, Extra: map[string]any{"quota_limit": 1.0, "quota_used": 1.0}}
			block(&account)
			ctx := sup3.WithWallet(context.Background(), sup3.Routing{GroupID: 7, ReadOnly: true})
			_, _, err := ResolveAssetAccount(ctx, &assetAccountAdmin{accounts: []Account{account}}, "meshy", sup3.AccountBinding(1, "test-only"))
			require.Error(t, err, "read-only quota exemption must preserve other account restrictions")
		})
	}
}

func TestAssetGroupIsolation(t *testing.T) {
	a := &assetAccountAdmin{accounts: []Account{
		{ID: 1, GroupIDs: []int64{8}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: 0, Credentials: map[string]any{"api_key": "other-group"}},
		{ID: 2, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: 10, Credentials: map[string]any{"api_key": "own-group", "model_mapping": map[string]any{"asset-fast": "meshy-6"}}},
	}}
	ctx := sup3.WithRouting(context.Background(), 7)
	p, binding, err := ResolveAssetAccount(ctx, a, "meshy", "")
	require.NoError(t, err)
	require.Equal(t, "own-group", p.(*sup3.RemoteProvider).Key)
	require.Equal(t, "meshy-6", p.(*sup3.RemoteProvider).ResolveModel("asset-fast"))
	_, _, err = ResolveAssetAccount(sup3.WithRouting(ctx, 8), a, "tripo", "")
	require.Error(t, err)
	_, _, err = ResolveAssetAccount(context.Background(), a, "meshy", "")
	require.Error(t, err)
	// Internal workers still resolve the submitted task after group changes.
	_, _, err = ResolveAssetAccount(context.Background(), a, "meshy", binding)
	require.NoError(t, err)
	a.accounts[1].GroupIDs = nil
	_, _, err = ResolveAssetAccount(ctx, a, "meshy", "")
	require.Error(t, err)
	a.group = &Group{ID: 7, Platform: "meshy", Status: "inactive"}
	_, _, err = ResolveAssetAccount(ctx, a, "meshy", binding)
	require.Error(t, err)
}

func TestAssetQuotesEnforceGroupAndAccountModels(t *testing.T) {
	a := &assetAccountAdmin{group: &Group{ID: 7, Platform: "meshy", Status: StatusActive, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"asset-fast"}}}, accounts: []Account{{ID: 1, GroupIDs: []int64{7}, Platform: "meshy", Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "private", "model_mapping": map[string]any{"asset-fast": "meshy-6"}}}}}
	e := sup3.NewEngine(nil, t.TempDir(), sup3.NewProvider("meshy", ""))
	e.ResolveProvider = func(ctx context.Context, p, b string) (sup3.Provider, string, error) {
		return ResolveAssetAccount(ctx, a, p, b)
	}
	quote := func(model string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/assets/quotes", strings.NewReader(`{"provider":"meshy","operation":"text_to_3d","model":"`+model+`","inputs":{"prompt":"crate"}}`))
		r = r.WithContext(sup3.WithRouting(r.Context(), 7))
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r, 1, 2)
		return w
	}
	w := quote("asset-fast")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"resolved_model":"meshy-6"`)
	require.Equal(t, 403, quote("meshy-7.1").Code)
	a.group.ModelAllowlist.Enabled = false
	require.Equal(t, 503, quote("meshy-7.1").Code, "account whitelist must still apply")
}
