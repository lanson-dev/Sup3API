package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/shopspring/decimal"
)

// ReserveAssetBilling runs inside the transaction that creates the job and its
// sup3_asset_holds row. The caller inserts the hold only after this succeeds.
func ReserveAssetBilling(ctx context.Context, tx *sql.Tx, j *sup3.Job) error {
	if err := validateAssetBilling(tx, j); err != nil {
		return err
	}
	if j.Billing.Status != "held" {
		return assetBillingError("invalid_billing", "asset reservation must be held", http.StatusBadRequest)
	}
	applied, err := claimAssetBilling(ctx, tx, j, "asset_hold:")
	if err != nil || !applied {
		return err
	}

	// Every reserve/settle takes these locks in this order. The user/account
	// locks serialize hold counts, and the key lock serializes quota admission.
	var userConcurrency int
	err = tx.QueryRowContext(ctx, `SELECT concurrency FROM users
		WHERE id=$1 AND status='active' AND deleted_at IS NULL FOR UPDATE`, j.OwnerID).Scan(&userConcurrency)
	if errors.Is(err, sql.ErrNoRows) {
		return assetBillingError("user_unavailable", "asset owner is unavailable", http.StatusForbidden)
	}
	if err != nil {
		return err
	}
	var quota, used float64
	var limits, usage [3]float64
	err = tx.QueryRowContext(ctx, `SELECT k.quota, k.quota_used,
		k.rate_limit_5h, k.rate_limit_1d, k.rate_limit_7d,
		CASE WHEN k.window_5h_start IS NULL OR k.window_5h_start+INTERVAL '5 hours'<=NOW() THEN 0 ELSE k.usage_5h END,
		CASE WHEN k.window_1d_start IS NULL OR k.window_1d_start+INTERVAL '24 hours'<=NOW() THEN 0 ELSE k.usage_1d END,
		CASE WHEN k.window_7d_start IS NULL OR k.window_7d_start+INTERVAL '7 days'<=NOW() THEN 0 ELSE k.usage_7d END
		FROM api_keys k WHERE k.id=$1 AND k.user_id=$2 AND k.group_id=$3
		AND k.status='active' AND k.deleted_at IS NULL AND (k.expires_at IS NULL OR k.expires_at>NOW())
		AND EXISTS (SELECT 1 FROM groups g WHERE g.id=k.group_id AND g.status='active' AND g.deleted_at IS NULL
			AND (g.platform=$4 OR g.platform='composite')) FOR UPDATE OF k`,
		j.KeyID, j.OwnerID, j.Billing.GroupID, j.Request.Provider).Scan(
		&quota, &used, &limits[0], &limits[1], &limits[2], &usage[0], &usage[1], &usage[2])
	if errors.Is(err, sql.ErrNoRows) {
		return assetBillingError("api_key_unavailable", "API key or asset group is unavailable", http.StatusForbidden)
	}
	if err != nil {
		return err
	}
	var accountConcurrency int
	err = tx.QueryRowContext(ctx, `SELECT a.concurrency FROM accounts a
		WHERE a.id=$1 AND a.platform=$2 AND a.type='apikey' AND a.status='active' AND a.schedulable
		AND a.deleted_at IS NULL AND (NOT a.auto_pause_on_expired OR a.expires_at IS NULL OR a.expires_at>NOW())
		AND (a.overload_until IS NULL OR a.overload_until<=NOW())
		AND (a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at<=NOW())
		AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until<=NOW())
		AND EXISTS (SELECT 1 FROM account_groups ag WHERE ag.account_id=a.id AND ag.group_id=$3)
		FOR UPDATE OF a`, j.Billing.AccountID, j.Request.Provider, j.Billing.GroupID).Scan(&accountConcurrency)
	if errors.Is(err, sql.ErrNoRows) {
		return assetBillingError("provider_account_unavailable", "asset account is unavailable", http.StatusServiceUnavailable)
	}
	if err != nil {
		return err
	}
	var ownerHeld, accountHeld int
	var keyHeld float64
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM sup3_asset_holds WHERE owner_id=$1),
		(SELECT COUNT(*) FROM sup3_asset_holds WHERE account_id=$2),
		(SELECT COALESCE(SUM(reserved),0) FROM sup3_asset_holds WHERE key_id=$3)`,
		j.OwnerID, j.Billing.AccountID, j.KeyID).Scan(&ownerHeld, &accountHeld, &keyHeld)
	if err != nil {
		return err
	}
	if userConcurrency > 0 && ownerHeld >= userConcurrency || accountConcurrency > 0 && accountHeld >= accountConcurrency {
		return assetBillingError("asset_concurrency_limit", "asset in-flight task limit reached", http.StatusTooManyRequests)
	}
	if assetBillingExceeds(quota, used, keyHeld, j.Billing.Reserved) {
		return assetBillingError("api_key_quota_exceeded", "API key remaining quota cannot cover the asset reservation", http.StatusPaymentRequired)
	}
	for i := range limits {
		if assetBillingExceeds(limits[i], usage[i], keyHeld, j.Billing.Reserved) {
			return assetBillingError("api_key_rate_limit_exceeded", "API key spending window cannot cover the asset reservation", http.StatusTooManyRequests)
		}
	}
	_, err = reserveUsageBillingBatchImageBalance(ctx, tx, &service.BatchImageBalanceHoldCommand{
		UserID: j.OwnerID, HoldAmount: j.Billing.Reserved,
	})
	if errors.Is(err, service.ErrBatchImageInsufficientBalance) {
		return assetBillingError("insufficient_balance", "wallet balance cannot cover the asset reservation", http.StatusPaymentRequired)
	}
	return err
}

// SettleAssetBilling requires the caller to hold the job row and verify its
// fencing token, live lease and previous billing snapshot in this transaction.
// The caller deletes the hold after this succeeds; this function never commits.
func SettleAssetBilling(ctx context.Context, tx *sql.Tx, j *sup3.Job) error {
	if err := validateAssetBilling(tx, j); err != nil {
		return err
	}
	if j.Billing.Status != "settled" && j.Billing.Status != "refunded" || j.Billing.Status == "refunded" && j.Billing.Charged != 0 {
		return assetBillingError("invalid_billing", "asset settlement must be settled or fully refunded", http.StatusBadRequest)
	}
	if j.Billing.Charged > j.Billing.Reserved {
		return assetBillingError("asset_settlement_exceeds_hold", "asset charge exceeds its reservation", http.StatusConflict)
	}
	applied, err := claimAssetBilling(ctx, tx, j, "asset:")
	if err != nil || !applied {
		return err
	}
	var owner, key, accountID int64
	var held float64
	err = tx.QueryRowContext(ctx, `SELECT owner_id,key_id,account_id,reserved FROM sup3_asset_holds WHERE job_id=$1 FOR UPDATE`,
		j.ID).Scan(&owner, &key, &accountID, &held)
	if errors.Is(err, sql.ErrNoRows) {
		return assetBillingError("asset_hold_missing", "asset reservation is missing", http.StatusConflict)
	}
	if err != nil {
		return err
	}
	if owner != j.OwnerID || key != j.KeyID || accountID != j.Billing.AccountID || held != j.Billing.Reserved {
		return assetBillingError("asset_hold_mismatch", "asset reservation does not match the job", http.StatusConflict)
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, j.OwnerID).Scan(&id); err != nil {
		return err
	}
	var keyDeleted, accountDeleted, hasKeyQuota, hasWindows bool
	if err := tx.QueryRowContext(ctx, `SELECT deleted_at IS NOT NULL, quota>0, rate_limit_5h>0 OR rate_limit_1d>0 OR rate_limit_7d>0
		FROM api_keys WHERE id=$1 FOR UPDATE`, j.KeyID).Scan(&keyDeleted, &hasKeyQuota, &hasWindows); err != nil {
		return err
	}
	var account service.Account
	var extra []byte
	if err := tx.QueryRowContext(ctx, `SELECT type,deleted_at IS NOT NULL,extra FROM accounts WHERE id=$1 FOR UPDATE`,
		j.Billing.AccountID).Scan(&account.Type, &accountDeleted, &extra); err != nil {
		return err
	}
	if len(extra) > 0 && !accountDeleted && j.Billing.Status == "settled" {
		if err := json.Unmarshal(extra, &account.Extra); err != nil {
			return err
		}
	}
	if _, err := captureUsageBillingBatchImageBalance(ctx, tx, &service.BatchImageBalanceHoldCommand{
		UserID: j.OwnerID, HoldAmount: held, ActualAmount: j.Billing.Charged,
	}); err != nil {
		return err
	}
	// Match gateway_usage_billing: unlimited keys/accounts do not accrue
	// historical usage against a limit the operator may add later.
	cmd := &service.UsageBillingCommand{UserID: j.OwnerID, APIKeyID: j.KeyID, AccountID: j.Billing.AccountID, AccountType: account.Type}
	if !keyDeleted && hasKeyQuota {
		cmd.APIKeyQuotaCost = j.Billing.Charged
	}
	if !keyDeleted && hasWindows {
		cmd.APIKeyRateLimitCost = j.Billing.Charged
	}
	if account.HasAnyQuotaLimit() {
		cmd.AccountQuotaCost = service.QuantizeUsageBillingAmount(j.Billing.BaseCost * j.Billing.AccountRateMultiplier)
		cmd.AccountQuotaHasDailyLimit = account.GetQuotaDailyLimit() > 0
		cmd.AccountQuotaHasWeeklyLimit = account.GetQuotaWeeklyLimit() > 0
	}
	if err := (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, cmd, &service.UsageBillingApplyResult{}); err != nil {
		return err
	}
	log := assetBillingUsageLog(j)
	_, err = (&usageLogRepository{}).createSingle(ctx, tx, log)
	return err
}

func validateAssetBilling(tx *sql.Tx, j *sup3.Job) error {
	if tx == nil || j == nil || j.Billing == nil || strings.TrimSpace(j.ID) == "" || j.OwnerID <= 0 || j.KeyID <= 0 || j.Billing.AccountID <= 0 || j.Billing.GroupID <= 0 {
		return assetBillingError("invalid_billing", "asset billing identity is missing", http.StatusBadRequest)
	}
	b := j.Billing
	for _, amount := range []float64{b.Reserved, b.Charged, b.BaseCost, b.RateMultiplier, b.AccountRateMultiplier} {
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 || amount >= 1e12 {
			return assetBillingError("invalid_billing", "asset billing amounts must be finite and non-negative", http.StatusBadRequest)
		}
	}
	if b.ProviderCostUSD != nil && (math.IsNaN(*b.ProviderCostUSD) || math.IsInf(*b.ProviderCostUSD, 0) || *b.ProviderCostUSD < 0 || *b.ProviderCostUSD >= 1e12) {
		return assetBillingError("invalid_billing", "asset provider cost is invalid", http.StatusBadRequest)
	}
	b.Reserved = service.QuantizeUsageBillingAmount(b.Reserved)
	b.Charged = service.QuantizeUsageBillingAmount(b.Charged)
	b.BaseCost = service.QuantizeUsageBillingAmount(b.BaseCost)
	if b.BaseCost*b.AccountRateMultiplier >= 1e12 || b.ProviderCostUSD != nil && *b.ProviderCostUSD*b.AccountRateMultiplier >= 1e12 {
		return assetBillingError("invalid_billing", "asset account cost exceeds the monetary range", http.StatusBadRequest)
	}
	return nil
}

func claimAssetBilling(ctx context.Context, tx *sql.Tx, j *sup3.Job, prefix string) (bool, error) {
	b := j.Billing
	fingerprint := service.HashUsageRequestPayload([]byte(fmt.Sprintf("%s|%d|%d|%d|%d|%.8f|%s", j.RequestHash,
		j.OwnerID, j.KeyID, b.GroupID, b.AccountID, b.Reserved, prefix)))
	if prefix == "asset:" {
		fingerprint = service.HashUsageRequestPayload([]byte(fmt.Sprintf("%s|%s|%.8f|%.8f", fingerprint, b.Status, b.Charged, b.BaseCost)))
	}
	applied, err := (&usageBillingRepository{}).claimUsageBillingRequest(ctx, tx, prefix+j.ID, j.KeyID, fingerprint)
	if errors.Is(err, service.ErrUsageBillingRequestConflict) {
		err = assetBillingError("asset_billing_conflict", "asset billing request conflicts with an earlier settlement", http.StatusConflict)
	}
	return applied, err
}

func assetBillingExceeds(limit, used, held, amount float64) bool {
	return limit > 0 && decimal.NewFromFloat(used).Add(decimal.NewFromFloat(held)).Add(decimal.NewFromFloat(amount)).GreaterThan(decimal.NewFromFloat(limit))
}

func assetBillingUsageLog(j *sup3.Job) *service.UsageLog {
	b := j.Billing
	model := j.Request.Model
	if model == "" {
		model = j.Request.Provider + "/" + j.Request.Operation
	}
	mode, tier, endpoint := "per_request", j.Request.Operation, "/v1/assets/jobs"
	log := &service.UsageLog{
		UserID: j.OwnerID, APIKeyID: j.KeyID, AccountID: b.AccountID, RequestID: "asset:" + j.ID,
		Model: model, RequestedModel: model, GroupID: &b.GroupID,
		RateMultiplier: b.RateMultiplier, AccountRateMultiplier: &b.AccountRateMultiplier,
		ActualCost: b.Charged, BillingType: service.BillingTypeBalance, RequestType: service.RequestTypeSync,
		BillingMode: &mode, BillingTier: &tier, InboundEndpoint: &endpoint,
	}
	if b.Status == "settled" {
		log.TotalCost = b.BaseCost
	}
	if b.ProviderCostUSD != nil {
		// Refunded tasks can still have a confirmed supplier cost. Existing
		// account-cost queries apply AccountRateMultiplier to this base value.
		stats := service.QuantizeUsageBillingAmount(*b.ProviderCostUSD)
		log.AccountStatsCost = &stats
	}
	if j.ResolvedModel != "" && j.ResolvedModel != model {
		log.UpstreamModel = &j.ResolvedModel
	}
	return log
}

func assetBillingError(code, message string, status int) *sup3.APIError {
	return &sup3.APIError{Code: code, Message: message, HTTPStatus: status}
}
