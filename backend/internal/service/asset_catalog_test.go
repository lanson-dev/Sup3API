package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/stretchr/testify/require"
)

type assetCapabilityAdmin struct {
	AdminService
	group                    *Group
	accounts                 []Account
	groupErr, accountsErr    error
	groupReads, accountReads int
}

func (a *assetCapabilityAdmin) GetGroup(_ context.Context, groupID int64) (*Group, error) {
	a.groupReads++
	return a.group, a.groupErr
}

func (a *assetCapabilityAdmin) ListAccountsForSchedulerScoreFilter(_ context.Context, _, _, _, _ string, _ int64, _ string) ([]Account, error) {
	a.accountReads++
	return append([]Account(nil), a.accounts...), a.accountsErr
}

func assetCapabilityAccount(id int64, platform string, groups []int64, mapping map[string]any) Account {
	credentials := map[string]any{"api_key": "fabricated-test-key"}
	if mapping != nil {
		credentials["model_mapping"] = mapping
	}
	return Account{ID: id, Platform: platform, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, GroupIDs: groups, Credentials: credentials}
}

func requireEmptyAssetCapability(t *testing.T, c sup3.Capability) {
	t.Helper()
	require.False(t, c.Available)
	require.Empty(t, c.Models)
	for _, models := range c.ModelsByOperation {
		require.Empty(t, models)
	}
	for _, detail := range c.OperationDetails {
		require.Empty(t, detail.(map[string]any)["models"])
	}
}

func TestFilterAssetCapabilityDeniesOtherGroupsWithoutLeakingModels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		groupID int64
		group   *Group
		err     error
	}{
		{name: "missing binding"},
		{name: "missing group", groupID: 7},
		{name: "deleted group", groupID: 7, err: ErrGroupNotFound},
		{name: "disabled group", groupID: 7, group: &Group{ID: 7, Platform: "meshy", Status: "disabled"}},
		{name: "other provider", groupID: 7, group: &Group{ID: 7, Platform: "tripo", Status: StatusActive}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			admin := &assetCapabilityAdmin{group: tc.group, groupErr: tc.err, accounts: []Account{assetCapabilityAccount(1, "meshy", []int64{8}, map[string]any{"private-other-group": "meshy-6"})}}
			capability := sup3.NewProvider("meshy", "").Capability()
			capability.OperationDetails["extra"] = map[string]any{"models": []string{"private-other-group"}}
			err := FilterAssetCapability(sup3.WithRouting(context.Background(), tc.groupID), admin, &capability)
			require.NoError(t, err, "denied provider must not fail the entire multi-provider catalog")
			requireEmptyAssetCapability(t, capability)
			require.Zero(t, admin.accountReads)
		})
	}
}

func TestFilterAssetCapabilityProjectsAliasesPerOperationWithConstantIO(t *testing.T) {
	account := assetCapabilityAccount(1, "meshy", []int64{7}, map[string]any{
		"public-fast": "meshy-6", "public-texture": "meshy-7", "public-unverified": "meshy-future",
		"wild-*": "meshy-6", "meshy-7.1": "meshy-7.5",
	})
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{"meshy-future": {ID: "meshy-future", Operations: []string{"text_to_3d"}}}})
	admin := &assetCapabilityAdmin{
		group:    &Group{ID: 7, Platform: PlatformComposite, Status: StatusActive, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"public-*", "wild-fixed", "meshy-7.1"}}},
		accounts: []Account{assetCapabilityAccount(2, "meshy", []int64{8}, map[string]any{"private-other-group": "meshy-6"}), account},
	}
	original := sup3.NewProvider("meshy", "").Capability()
	capability := original
	require.NoError(t, FilterAssetCapability(sup3.WithRouting(context.Background(), 7), admin, &capability))
	require.True(t, capability.Available)
	require.Equal(t, []string{"meshy-7.1", "public-fast", "wild-fixed"}, capability.ModelsByOperation["text_to_3d"])
	require.Equal(t, []string{"public-fast", "public-texture", "wild-fixed"}, capability.ModelsByOperation["retexture"])
	require.Equal(t, capability.ModelsByOperation["text_to_3d"], capability.Models, "top-level catalog retains generation-only semantics")
	for operation, models := range capability.ModelsByOperation {
		require.Equal(t, models, capability.OperationDetails[operation].(map[string]any)["models"])
		require.NotContains(t, models, "public-unverified")
		require.NotContains(t, models, "private-other-group")
		require.NotContains(t, models, "wild-*")
	}
	require.Equal(t, 1, admin.groupReads)
	require.Equal(t, 1, admin.accountReads)
	require.Contains(t, original.ModelsByOperation["text_to_3d"], "meshy-7.5", "do not mutate provider catalog storage")
	require.Contains(t, original.OperationDetails["retexture"].(map[string]any)["models"], "meshy-7")
}

func TestFilterAssetCapabilityHonorsActualAccountPriority(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		firstID, firstPriority int64
		firstTarget            string
	}{
		{name: "priority", firstID: 9, firstPriority: -1, firstTarget: "unverified"},
		{name: "ID tie break", firstID: 1, firstTarget: "unverified"},
		{name: "different operation", firstID: 1, firstTarget: "meshy-7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := assetCapabilityAccount(tc.firstID, "meshy", []int64{7}, map[string]any{"public-alias": tc.firstTarget})
			first.Priority = int(tc.firstPriority)
			second := assetCapabilityAccount(2, "meshy", []int64{7}, map[string]any{"public-alias": "meshy-6"})
			admin := &assetCapabilityAdmin{group: &Group{ID: 7, Platform: "meshy", Status: StatusActive}, accounts: []Account{second, first}}
			capability := sup3.NewProvider("meshy", "").Capability()
			require.NoError(t, FilterAssetCapability(sup3.WithRouting(context.Background(), 7), admin, &capability))
			require.NotContains(t, capability.ModelsByOperation["text_to_3d"], "public-alias", "quotes select the first supporting account, even if its target cannot execute this operation")
			if tc.firstTarget == "meshy-7" {
				require.Contains(t, capability.ModelsByOperation["retexture"], "public-alias")
			}
		})
	}
	first := assetCapabilityAccount(1, "meshy", []int64{7}, map[string]any{"another-alias": "meshy-7"})
	second := assetCapabilityAccount(2, "meshy", []int64{7}, map[string]any{"public-alias": "meshy-6"})
	admin := &assetCapabilityAdmin{group: &Group{ID: 7, Platform: "meshy", Status: StatusActive}, accounts: []Account{first, second}}
	capability := sup3.NewProvider("meshy", "").Capability()
	require.NoError(t, FilterAssetCapability(sup3.WithRouting(context.Background(), 7), admin, &capability))
	require.Contains(t, capability.ModelsByOperation["text_to_3d"], "public-alias", "skip accounts that do not support the public model")
}

func TestFilterAssetCapabilityRejectsUnavailableAccounts(t *testing.T) {
	for _, mutate := range []struct {
		name  string
		apply func(*Account)
	}{
		{"other group", func(a *Account) { a.GroupIDs = []int64{8} }},
		{"other provider", func(a *Account) { a.Platform = "tripo" }},
		{"other type", func(a *Account) { a.Type = AccountTypeOAuth }},
		{"disabled", func(a *Account) { a.Status = "disabled" }},
		{"not schedulable", func(a *Account) { a.Schedulable = false }},
		{"missing key", func(a *Account) { a.Credentials["api_key"] = "" }},
		{"invalid transport", func(a *Account) { a.Credentials["base_url"] = "https://untrusted.example" }},
		{"cooldown", func(a *Account) { until := time.Now().Add(time.Hour); a.TempUnschedulableUntil = &until }},
	} {
		t.Run(mutate.name, func(t *testing.T) {
			account := assetCapabilityAccount(1, "meshy", []int64{7}, map[string]any{"private-unavailable": "meshy-6"})
			mutate.apply(&account)
			admin := &assetCapabilityAdmin{group: &Group{ID: 7, Platform: "meshy", Status: StatusActive}, accounts: []Account{account}}
			capability := sup3.NewProvider("meshy", "").Capability()
			require.NoError(t, FilterAssetCapability(sup3.WithRouting(context.Background(), 7), admin, &capability))
			requireEmptyAssetCapability(t, capability)
		})
	}
}

func TestFilterAssetCapabilityUnmappedAccountsAndIOFailure(t *testing.T) {
	for _, platform := range []string{"tripo", "meshy"} {
		admin := &assetCapabilityAdmin{group: &Group{ID: 7, Platform: platform, Status: StatusActive}, accounts: []Account{assetCapabilityAccount(1, platform, []int64{7}, nil)}}
		capability := sup3.NewProvider(platform, "").Capability()
		expected := capability.ModelsByOperation
		require.NoError(t, FilterAssetCapability(sup3.WithRouting(context.Background(), 7), admin, &capability))
		require.True(t, capability.Available)
		require.Equal(t, expected, capability.ModelsByOperation)
	}
	ioErr := errors.New("catalog repository unavailable")
	for _, groupFailure := range []bool{true, false} {
		admin := &assetCapabilityAdmin{group: &Group{ID: 7, Platform: "meshy", Status: StatusActive}}
		if groupFailure {
			admin.groupErr = ioErr
		} else {
			admin.accountsErr = ioErr
		}
		capability := sup3.NewProvider("meshy", "").Capability()
		require.ErrorIs(t, FilterAssetCapability(sup3.WithRouting(context.Background(), 7), admin, &capability), ioErr)
		requireEmptyAssetCapability(t, capability)
	}
}

func TestFilterAssetCapabilityRetainsAvailabilityForModelLessOperations(t *testing.T) {
	admin := &assetCapabilityAdmin{
		group:    &Group{ID: 7, Platform: "meshy", Status: StatusActive, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"not-configured"}}},
		accounts: []Account{assetCapabilityAccount(1, "meshy", []int64{7}, map[string]any{"configured-alias": "meshy-6"})},
	}
	ctx := sup3.WithRouting(context.Background(), 7)
	capability := sup3.NewProvider("meshy", "").Capability()
	require.NoError(t, FilterAssetCapability(ctx, admin, &capability))
	require.True(t, capability.Available, "Meshy rig and animate do not use model versions")
	require.Empty(t, capability.Models)
	for _, models := range capability.ModelsByOperation {
		require.Empty(t, models)
	}
	_, _, err := ResolveAssetAccount(ctx, admin, "meshy", "")
	require.NoError(t, err, "availability matches the resolver when no model is requested")
}
