package service

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/sup3"
)

// FilterAssetCapability projects the verified provider catalog onto the current
// group's public names. It uses the same first eligible account as task routing;
// a lower-priority account cannot make an unusable mapping appear callable.
func FilterAssetCapability(ctx context.Context, admin AdminService, c *sup3.Capability) error {
	if c == nil {
		return &sup3.APIError{Code: "invalid_provider", Message: "asset capability is required", HTTPStatus: http.StatusBadRequest}
	}
	catalog := c.ModelsByOperation
	filtered := make(map[string][]string, len(catalog))
	for operation := range catalog {
		filtered[operation] = []string{}
	}
	c.Available = false
	applyAssetCapabilityModels(c, filtered)
	if !IsAssetPlatform(c.Provider) {
		return &sup3.APIError{Code: "invalid_provider", Message: "unknown asset provider", HTTPStatus: http.StatusBadRequest}
	}
	groupID := sup3.RoutingFromContext(ctx).GroupID
	if groupID <= 0 {
		return nil
	}
	group, err := admin.GetGroup(ctx, groupID)
	if err != nil {
		if errors.Is(err, ErrGroupNotFound) {
			return nil
		}
		return err
	}
	if group == nil || group.Status != StatusActive || (group.Platform != c.Provider && group.Platform != PlatformComposite) {
		return nil
	}
	accounts, err := admin.ListAccountsForSchedulerScoreFilter(ctx, c.Provider, AccountTypeAPIKey, StatusActive, "", groupID, "")
	if err != nil {
		return err
	}
	accounts = slices.DeleteFunc(accounts, func(a Account) bool {
		return a.Platform != c.Provider || a.Type != AccountTypeAPIKey || !a.IsSchedulable() || !slices.Contains(a.GroupIDs, groupID) || ValidateAssetAccount(&a) != nil
	})
	sort.Slice(accounts, func(i, j int) bool {
		if accounts[i].Priority != accounts[j].Priority {
			return accounts[i].Priority < accounts[j].Priority
		}
		return accounts[i].ID < accounts[j].ID
	})
	if len(accounts) == 0 {
		return nil
	}
	// Only exact names can be enumerated. A group may name an exact public alias
	// served by an account wildcard, but wildcard patterns themselves are hidden.
	aliases := []string{}
	for i := range accounts {
		for name := range accounts[i].GetModelMapping() {
			aliases = append(aliases, name)
		}
	}
	if group.ModelAllowlist.Enabled {
		aliases = append(aliases, group.ModelAllowlist.Models...)
	}
	sort.Strings(aliases)
	for operation, targets := range catalog {
		candidates := append(slices.Clone(targets), aliases...)
		seen := map[string]bool{}
		for _, name := range candidates {
			if name == "" || name != strings.TrimSpace(name) || strings.Contains(name, "*") || seen[name] || !group.ModelAllowlist.Allows(name) {
				continue
			}
			seen[name] = true
			for i := range accounts {
				account := &accounts[i]
				if !account.IsModelSupported(name) {
					continue
				}
				if slices.Contains(targets, account.GetMappedModel(name)) {
					filtered[operation] = append(filtered[operation], name)
				}
				break
			}
		}
	}
	c.Available = true
	applyAssetCapabilityModels(c, filtered)
	return nil
}

func applyAssetCapabilityModels(c *sup3.Capability, models map[string][]string) {
	c.ModelsByOperation = models
	// Keep the provider contract: top-level models is the generation catalog.
	c.Models = append([]string{}, models["text_to_3d"]...)
	// Copy each detail before replacing model lists; never edit a provider's
	// shared catalog or leave an unfiltered alternate list in operation_details.
	details := make(map[string]any, len(c.OperationDetails)+len(models))
	for operation, raw := range c.OperationDetails {
		detail, _ := raw.(map[string]any)
		copy := maps.Clone(detail)
		if copy == nil {
			copy = map[string]any{}
		}
		copy["models"] = append([]string{}, models[operation]...)
		details[operation] = copy
	}
	for operation, versions := range models {
		if _, ok := details[operation]; !ok {
			details[operation] = map[string]any{"models": append([]string{}, versions...)}
		}
	}
	c.OperationDetails = details
}
