package service

import (
	"context"
	"math"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// ProbeAPIKeyGroup checks scheduler eligibility without reserving slots,
// registering sessions, setting account errors, or binding sticky accounts.
func (s *GatewayService) ProbeAPIKeyGroup(ctx context.Context, group *Group, model, kind string) (APIKeyGroupAvailability, error) {
	availability := APIKeyGroupAvailability{}
	if primary, restricted := primaryOnlyGroupFromContext(ctx); restricted && (group == nil || group.ID != primary) {
		return APIKeyGroupAvailability{}, nil
	}
	ctx = s.withGroupContext(ctx, group)
	platform, forced := PlatformDeepseek, true
	var fileOwner int64
	capability := OpenAIEndpointCapabilityDeepseekTools
	if kind == DeepseekToolsGroupKind {
		probe, _ := ctx.Value(openAIFileProbe{}).(bool)
		if probe && group != nil && group.Platform == PlatformOpenAI {
			platform = PlatformOpenAI
			capability = OpenAIEndpointCapabilityFiles
			ctx = WithOpenAIFileScope(ctx)
		} else if group == nil || group.Platform != PlatformDeepseek && group.Platform != PlatformComposite {
			return APIKeyGroupAvailability{}, nil
		}
		if fileID, ok := ctx.Value(deepseekGroupFileKey{}).(string); ok {
			userID, _ := ctx.Value(ctxkey.UserID).(int64)
			binding, err := lookupDeepseekFileBinding(ctx, s.cache, userID, []string{fileID})
			if err != nil {
				return APIKeyGroupAvailability{}, err
			}
			fileOwner = binding.accountID
		}
	} else {
		var err error
		ctx, platform, forced, err = s.resolvePlatform(ctx, &group.ID, group, model)
		if err != nil {
			return APIKeyGroupAvailability{}, nil
		}
		if group.Platform == PlatformComposite {
			decision, ok, err := s.resolveCompositeRouteDecision(ctx, group, model, CompositeRouteEndpointAny)
			if err != nil {
				return APIKeyGroupAvailability{}, err
			}
			if !ok {
				return APIKeyGroupAvailability{}, nil
			}
			// Pools retain the public model; each candidate applies its own mapping.
			if !isCompositePoolDecision(decision) {
				model = decision.UpstreamModel
			}
			ctx = WithCompositeRouteDecision(ctx, decision)
		}
	}
	if kind == "token" {
		ctx, _ = WithGatewayTokenRequestPricing(ctx)
		ctx = s.withGatewayProfitControlGate(ctx, &group.ID)
	}
	if s.checkChannelPricingRestriction(ctx, &group.ID, model) {
		availability.UnavailableReason = "channel_model_restricted"
		return availability, nil
	}
	// Match normal scheduling: only upstream billing restricts account-mapped models.
	needsUpstreamCheck := s.needsUpstreamChannelRestrictionCheck(ctx, &group.ID)
	accounts, _, err := s.listSchedulableAccounts(ctx, &group.ID, platform, forced)
	if err != nil {
		availability.UnavailableReason = "account_lookup_failed"
		return availability, err
	}
	availability.AccountCount = len(accounts)
	ctx = s.withWindowCostPrefetch(ctx, accounts)
	ctx = s.withRPMPrefetch(ctx, accounts)
	eligible := make([]AccountWithConcurrency, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		reason := ""
		switch {
		case kind == DeepseekToolsGroupKind && (!account.SupportsOpenAIEndpointCapability(capability) || !account.matchesSchedulingGroup(&group.ID) || (fileOwner != 0 && fileOwner != account.ID)):
			reason = "capability_unsupported"
		case !s.isAccountSchedulableForSelection(account):
			reason = "not_schedulable"
		case !s.isGatewayAccountProfitEligible(ctx, account):
			reason = "profit_control"
		case group.RequirePrivacySet && !account.IsPrivacySet():
			reason = "privacy_required"
		case model != "" && !s.gatewaySchedulingModelSupported(ctx, account, model, &group.ID):
			reason = "model_unsupported"
		case !s.isAccountSchedulableForModelSelection(ctx, account, model):
			reason = "model_unavailable"
		case !s.isAccountSchedulableForQuota(account):
			reason = "quota_exhausted"
		case !s.isAccountSchedulableForWindowCost(ctx, account, false):
			reason = "window_cost_limit"
		case !s.isAccountSchedulableForRPM(ctx, account, false):
			reason = "rpm_limit"
		case needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, group.ID, account, model):
			reason = "channel_upstream_restricted"
		}
		if reason != "" {
			if availability.AccountExclusions == nil {
				availability.AccountExclusions = make(map[string]int)
			}
			availability.AccountExclusions[reason]++
			continue
		}
		eligible = append(eligible, AccountWithConcurrency{ID: account.ID, MaxConcurrency: account.Concurrency})
	}
	if len(eligible) == 0 {
		availability.UnavailableReason = "no_eligible_accounts"
		if len(accounts) == 0 {
			availability.UnavailableReason = "no_schedulable_accounts"
		}
		return availability, nil
	}
	if s.concurrencyService == nil {
		availability.Available = true
		return availability, nil
	}
	loads, err := s.concurrencyService.GetAccountsLoadBatch(ctx, eligible)
	if err != nil {
		availability.UnavailableReason = "account_load_failed"
		return availability, err
	}
	minLoad := math.Inf(1)
	for _, account := range eligible {
		if account.MaxConcurrency <= 0 {
			availability.Available = true
			return availability, nil
		}
		load, ok := loads[account.ID]
		if !ok || load == nil {
			continue
		}
		ratio := float64(load.CurrentConcurrency) / float64(account.MaxConcurrency)
		if ratio < minLoad {
			minLoad = ratio
		}
	}
	if math.IsInf(minLoad, 1) {
		availability.UnavailableReason = "account_load_missing"
		return availability, nil
	}
	availability.Available, availability.Busy, availability.Load = true, minLoad >= 1, minLoad
	return availability, nil
}
