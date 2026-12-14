//go:build unit

package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func assetBillingTestJob() *sup3.Job {
	return &sup3.Job{ID: "job_billing", OwnerID: 1, KeyID: 2, RequestHash: "request-hash",
		Request: sup3.Request{Provider: "meshy", Operation: "text_to_3d", Model: "meshy-7.1"},
		Billing: &sup3.Billing{Reserved: 10, Status: "held", Unit: "usd", BillingTerms: sup3.BillingTerms{
			GroupID: 3, AccountID: 4, BaseCost: 4, RateMultiplier: 1.5, AccountRateMultiplier: 0.5}}}
}

func assetBillingTestTx(t *testing.T) (*sql.Tx, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	return tx, mock
}

func expectAssetBillingClaim(mock sqlmock.Sqlmock, prefix string, j *sup3.Job) {
	mock.ExpectQuery("INSERT INTO usage_billing_dedup").WithArgs(prefix+j.ID, j.KeyID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery("SELECT request_fingerprint.*usage_billing_dedup_archive").WithArgs(prefix+j.ID, j.KeyID).
		WillReturnError(sql.ErrNoRows)
}

func expectAssetBillingAdmission(mock sqlmock.Sqlmock, j *sup3.Job, userLimit, accountLimit, ownerHeld, accountHeld int, quota, used, keyHeld, windowLimit, windowUsed float64) {
	mock.ExpectQuery("SELECT concurrency FROM users.*FOR UPDATE").WithArgs(j.OwnerID).
		WillReturnRows(sqlmock.NewRows([]string{"concurrency"}).AddRow(userLimit))
	mock.ExpectQuery("SELECT k.quota, k.quota_used,.*FOR UPDATE OF k").WithArgs(j.KeyID, j.OwnerID, j.Billing.GroupID, j.Request.Provider).
		WillReturnRows(sqlmock.NewRows([]string{"quota", "quota_used", "limit5h", "limit1d", "limit7d", "used5h", "used1d", "used7d"}).
			AddRow(quota, used, windowLimit, 0, 0, windowUsed, 0, 0))
	mock.ExpectQuery("SELECT a.concurrency FROM accounts a.*FOR UPDATE OF a").WithArgs(j.Billing.AccountID, j.Request.Provider, j.Billing.GroupID).
		WillReturnRows(sqlmock.NewRows([]string{"concurrency"}).AddRow(accountLimit))
	mock.ExpectQuery("SELECT.*COUNT.*sup3_asset_holds.*SUM\\(reserved\\)").WithArgs(j.OwnerID, j.Billing.AccountID, j.KeyID).
		WillReturnRows(sqlmock.NewRows([]string{"owner_held", "account_held", "key_held"}).AddRow(ownerHeld, accountHeld, keyHeld))
}

func TestReserveAssetBillingIncludesInFlightQuotaAndWindows(t *testing.T) {
	tests := []struct {
		name                                     string
		userLimit, accountLimit, owner, account  int
		quota, used, keyHeld, window, windowUsed float64
		code                                     string
	}{
		{name: "user concurrency", userLimit: 1, owner: 1, code: "asset_concurrency_limit"},
		{name: "account concurrency", accountLimit: 2, account: 2, code: "asset_concurrency_limit"},
		{name: "key quota includes reservations", quota: 15, used: 1, keyHeld: 5, code: "api_key_quota_exceeded"},
		{name: "key window includes reservations", window: 15, windowUsed: 1, keyHeld: 5, code: "api_key_rate_limit_exceeded"},
		{name: "exact remaining quota admitted", quota: 15, used: 1, keyHeld: 4, window: 15, windowUsed: 1},
		{name: "nonpositive concurrency unlimited", userLimit: -1, accountLimit: 0, owner: 99, account: 99},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := assetBillingTestJob()
			tx, mock := assetBillingTestTx(t)
			expectAssetBillingClaim(mock, "asset_hold:", j)
			expectAssetBillingAdmission(mock, j, tt.userLimit, tt.accountLimit, tt.owner, tt.account, tt.quota, tt.used, tt.keyHeld, tt.window, tt.windowUsed)
			if tt.code == "" {
				mock.ExpectQuery(reserveBatchImageHoldSQL).WithArgs(10.0, j.OwnerID).
					WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(90, 10))
			}
			mock.ExpectRollback()
			err := ReserveAssetBilling(context.Background(), tx, j)
			if tt.code == "" {
				require.NoError(t, err)
			} else {
				var apiErr *sup3.APIError
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, tt.code, apiErr.Code)
			}
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestReserveAssetBillingRejectsUnavailableIdentityBeforeFreezing(t *testing.T) {
	for _, stage := range []string{"user", "key", "account"} {
		t.Run(stage, func(t *testing.T) {
			j := assetBillingTestJob()
			tx, mock := assetBillingTestTx(t)
			expectAssetBillingClaim(mock, "asset_hold:", j)
			user := mock.ExpectQuery("SELECT concurrency FROM users.*status='active'.*deleted_at IS NULL FOR UPDATE").WithArgs(j.OwnerID)
			if stage == "user" {
				user.WillReturnError(sql.ErrNoRows)
			} else {
				user.WillReturnRows(sqlmock.NewRows([]string{"concurrency"}).AddRow(0))
				key := mock.ExpectQuery("SELECT k.quota.*k.user_id=\\$2 AND k.group_id=\\$3.*k.status='active'.*k.expires_at>NOW\\(\\).*FOR UPDATE OF k").
					WithArgs(j.KeyID, j.OwnerID, j.Billing.GroupID, j.Request.Provider)
				if stage == "key" {
					key.WillReturnError(sql.ErrNoRows)
				} else {
					key.WillReturnRows(sqlmock.NewRows([]string{"q", "u", "l5", "l1", "l7", "u5", "u1", "u7"}).AddRow(0, 0, 0, 0, 0, 0, 0, 0))
					mock.ExpectQuery("SELECT a.concurrency.*account_groups.*FOR UPDATE OF a").WithArgs(j.Billing.AccountID, j.Request.Provider, j.Billing.GroupID).
						WillReturnError(sql.ErrNoRows)
				}
			}
			mock.ExpectRollback()
			var apiErr *sup3.APIError
			require.ErrorAs(t, ReserveAssetBilling(context.Background(), tx, j), &apiErr)
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestReserveAssetBillingInsufficientWalletAndQuantization(t *testing.T) {
	j := assetBillingTestJob()
	j.Billing.Reserved = 10.000000004
	tx, mock := assetBillingTestTx(t)
	expectAssetBillingClaim(mock, "asset_hold:", j)
	expectAssetBillingAdmission(mock, j, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	mock.ExpectQuery(reserveBatchImageHoldSQL).WithArgs(10.0, j.OwnerID).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(userExistsForBillingSQL).WithArgs(j.OwnerID).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	mock.ExpectRollback()
	var apiErr *sup3.APIError
	require.ErrorAs(t, ReserveAssetBilling(context.Background(), tx, j), &apiErr)
	require.Equal(t, "insufficient_balance", apiErr.Code)
	require.Equal(t, http.StatusPaymentRequired, apiErr.HTTPStatus)
	require.Equal(t, 10.0, j.Billing.Reserved)
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

func expectAssetBillingSettlementLocks(mock sqlmock.Sqlmock, j *sup3.Job, keyDeleted, accountDeleted bool) {
	mock.ExpectQuery("SELECT owner_id,key_id,account_id,reserved FROM sup3_asset_holds.*FOR UPDATE").WithArgs(j.ID).
		WillReturnRows(sqlmock.NewRows([]string{"owner", "key", "account", "reserved"}).AddRow(j.OwnerID, j.KeyID, j.Billing.AccountID, j.Billing.Reserved))
	mock.ExpectQuery("SELECT id FROM users.*FOR UPDATE").WithArgs(j.OwnerID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(j.OwnerID))
	mock.ExpectQuery("SELECT deleted_at IS NOT NULL, quota>0.*FROM api_keys.*FOR UPDATE").WithArgs(j.KeyID).
		WillReturnRows(sqlmock.NewRows([]string{"deleted", "quota", "windows"}).AddRow(keyDeleted, true, true))
	mock.ExpectQuery("SELECT type,deleted_at IS NOT NULL,extra FROM accounts.*FOR UPDATE").WithArgs(j.Billing.AccountID).
		WillReturnRows(sqlmock.NewRows([]string{"type", "deleted", "extra"}).AddRow("apikey", accountDeleted, `{"quota_limit":100}`))
}

func expectAssetBillingLog(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("INSERT INTO usage_logs").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(123, time.Now()))
}

func TestSettleAssetBillingCapturesOnceAndUsesSharedQuotaEffects(t *testing.T) {
	j := assetBillingTestJob()
	j.Billing.Status, j.Billing.Charged = "settled", 6
	tx, mock := assetBillingTestTx(t)
	expectAssetBillingClaim(mock, "asset:", j)
	expectAssetBillingSettlementLocks(mock, j, false, false)
	mock.ExpectQuery(captureBatchImageHoldSQL).WithArgs(10.0, 6.0, j.OwnerID).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen"}).AddRow(94, 0))
	mock.ExpectQuery("UPDATE api_keys.*SET quota_used").WithArgs(6.0, j.KeyID, service.StatusAPIKeyActive, service.StatusAPIKeyQuotaExhausted).
		WillReturnRows(sqlmock.NewRows([]string{"exhausted"}).AddRow(false))
	mock.ExpectExec("UPDATE api_keys SET.*usage_5h").WithArgs(6.0, j.KeyID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("UPDATE accounts SET extra").WithArgs(2.0, j.Billing.AccountID).
		WillReturnRows(sqlmock.NewRows([]string{"total", "limit", "daily", "daily_limit", "weekly", "weekly_limit"}).AddRow(2, 0, 0, 0, 0, 0))
	expectAssetBillingLog(mock)
	mock.ExpectRollback()
	require.NoError(t, SettleAssetBilling(context.Background(), tx, j))
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettleAssetBillingRefundAndDeletedAccountsReleaseFunds(t *testing.T) {
	for _, status := range []string{"settled", "refunded"} {
		t.Run(status, func(t *testing.T) {
			j := assetBillingTestJob()
			j.Billing.Status = status
			if status == "settled" {
				j.Billing.Charged = 6
			}
			tx, mock := assetBillingTestTx(t)
			expectAssetBillingClaim(mock, "asset:", j)
			expectAssetBillingSettlementLocks(mock, j, true, true)
			mock.ExpectQuery(captureBatchImageHoldSQL).WithArgs(10.0, j.Billing.Charged, j.OwnerID).
				WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen"}).AddRow(100-j.Billing.Charged, 0))
			expectAssetBillingLog(mock)
			mock.ExpectRollback()
			require.NoError(t, SettleAssetBilling(context.Background(), tx, j))
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSettleAssetBillingRequiresMatchingHold(t *testing.T) {
	for _, mismatch := range []string{"missing", "owner", "key", "account", "amount"} {
		t.Run(mismatch, func(t *testing.T) {
			j := assetBillingTestJob()
			j.Billing.Status, j.Billing.Charged = "settled", 6
			tx, mock := assetBillingTestTx(t)
			expectAssetBillingClaim(mock, "asset:", j)
			query := mock.ExpectQuery("SELECT owner_id,key_id,account_id,reserved.*FOR UPDATE").WithArgs(j.ID)
			owner, key, account, amount := j.OwnerID, j.KeyID, j.Billing.AccountID, j.Billing.Reserved
			switch mismatch {
			case "owner":
				owner++
			case "key":
				key++
			case "account":
				account++
			case "amount":
				amount++
			}
			if mismatch == "missing" {
				query.WillReturnError(sql.ErrNoRows)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"owner", "key", "account", "amount"}).AddRow(owner, key, account, amount))
			}
			mock.ExpectRollback()
			var apiErr *sup3.APIError
			require.ErrorAs(t, SettleAssetBilling(context.Background(), tx, j), &apiErr)
			require.Equal(t, http.StatusConflict, apiErr.HTTPStatus)
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAssetBillingRejectsInvalidAmountsBeforeSQL(t *testing.T) {
	for _, invalid := range []float64{-1, math.NaN(), math.Inf(1), 1e12} {
		t.Run(fmt.Sprint(invalid), func(t *testing.T) {
			j := assetBillingTestJob()
			j.Billing.Reserved = invalid
			tx, mock := assetBillingTestTx(t)
			mock.ExpectRollback()
			require.Error(t, ReserveAssetBilling(context.Background(), tx, j))
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
	for _, state := range []string{"overcharge", "charged refund", "review"} {
		t.Run(state, func(t *testing.T) {
			j := assetBillingTestJob()
			j.Billing.Status, j.Billing.Charged = "settled", 11
			if state == "charged refund" {
				j.Billing.Status, j.Billing.Charged = "refunded", 1
			}
			if state == "review" {
				j.Billing.Status, j.Billing.Charged = "review", 0
			}
			tx, mock := assetBillingTestTx(t)
			mock.ExpectRollback()
			require.Error(t, SettleAssetBilling(context.Background(), tx, j))
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAssetBillingUsageLogHasRealCostAndNoInventedMedia(t *testing.T) {
	j := assetBillingTestJob()
	j.Billing.Status, j.Billing.Charged = "settled", 6
	j.ResolvedModel = "meshy-upstream-model"
	providerCost := 0.6
	j.Billing.ProviderCostUSD = &providerCost
	log := assetBillingUsageLog(j)
	require.Equal(t, "asset:job_billing", log.RequestID)
	require.Equal(t, "per_request", *log.BillingMode)
	require.Equal(t, "text_to_3d", *log.BillingTier)
	require.Equal(t, 4.0, log.TotalCost)
	require.Equal(t, 6.0, log.ActualCost)
	require.Equal(t, 0.6, *log.AccountStatsCost)
	require.Equal(t, 0.3, *log.AccountStatsCost**log.AccountRateMultiplier)
	require.Equal(t, j.ResolvedModel, *log.UpstreamModel)
	require.Zero(t, log.TotalTokens())
	require.Zero(t, log.ImageCount)
	require.Zero(t, log.VideoCount)
	j.Request.Model, j.Billing.ProviderCostUSD = "", nil
	require.Equal(t, "meshy/text_to_3d", assetBillingUsageLog(j).Model)
	require.Nil(t, assetBillingUsageLog(j).AccountStatsCost)
	j.Billing.Status, j.Billing.Charged = "refunded", 0
	require.Zero(t, assetBillingUsageLog(j).TotalCost)
	require.False(t, assetBillingExceeds(0.3, 0.1, 0.1, 0.1))
}

// This opt-in test owns a random schema; it never reads or changes application
// rows. It uses the current Ent schema so SQL runs against real field types.
func TestAssetBillingPostgres(t *testing.T) {
	dsn := os.Getenv("SUP3_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUP3_TEST_DSN for isolated asset billing PostgreSQL checks")
	}
	ctx := context.Background()
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	schema := "asset_billing_" + strings.ToLower(rand.Text())
	_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn+" search_path="+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, err := admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE")
		require.NoError(t, err)
	})
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	// Several usage fields are maintained by SQL migrations instead of Ent.
	for _, name := range []string{
		"027_usage_billing_consistency.sql", "046_add_usage_log_reasoning_effort.sql",
		"060_add_usage_log_openai_ws_mode.sql", "061_add_usage_log_request_type.sql",
		"070_add_usage_log_service_tier.sql", "071_add_usage_billing_dedup.sql",
		"073_add_usage_billing_dedup_archive.sql", "074_add_usage_log_endpoints.sql",
		"087_usage_log_billing_mode.sql", "089_usage_log_image_output_tokens.sql",
		"179_usage_log_image_input_tokens.sql", "194_add_usage_log_upstream_response_model.sql",
		"231_add_usage_log_requested_reasoning_effort.sql", "231_add_usage_log_native_compaction_v2.sql",
		"232_add_usage_log_upstream_request_id.sql",
	} {
		migration, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, string(migration))
		require.NoError(t, err, name)
	}
	_, err = db.ExecContext(ctx, `ALTER TABLE usage_logs ADD COLUMN account_stats_cost NUMERIC(20,10), ADD COLUMN session_id VARCHAR(255);
		CREATE TABLE sup3_asset_holds (job_id TEXT PRIMARY KEY,owner_id BIGINT,key_id BIGINT,account_id BIGINT,reserved NUMERIC(20,8));
		SELECT setval(pg_get_serial_sequence('groups','id'),3,false);
		SELECT setval(pg_get_serial_sequence('accounts','id'),4,false);
		SELECT setval(pg_get_serial_sequence('api_keys','id'),2,false)`)
	require.NoError(t, err)
	_, err = client.User.Create().SetEmail("asset-billing@example.invalid").SetPasswordHash("test-only").SetStatus("active").SetBalance(100).SetConcurrency(0).Save(ctx)
	require.NoError(t, err)
	_, err = client.Group.Create().SetName("asset-billing").SetPlatform("meshy").SetStatus("active").Save(ctx)
	require.NoError(t, err)
	_, err = client.Account.Create().SetName("asset-billing").SetPlatform("meshy").SetType("apikey").SetStatus("active").
		SetCredentials(map[string]any{}).SetExtra(map[string]any{"quota_limit": 100}).SetSchedulable(true).SetConcurrency(0).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(4).SetGroupID(3).SetPriority(1).Save(ctx)
	require.NoError(t, err)
	_, err = client.APIKey.Create().SetUserID(1).SetGroupID(3).SetKey("asset-test-only").SetName("test").SetStatus("active").SetQuota(15).Save(ctx)
	require.NoError(t, err)
	reserve := func(j *sup3.Job) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := ReserveAssetBilling(ctx, tx, j); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sup3_asset_holds VALUES($1,$2,$3,$4,$5)`, j.ID, j.OwnerID, j.KeyID, j.Billing.AccountID, j.Billing.Reserved)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	settle := func(j *sup3.Job) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := SettleAssetBilling(ctx, tx, j); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sup3_asset_holds WHERE job_id=$1`, j.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	assertFunds := func(balance, frozen float64) {
		t.Helper()
		var actualBalance, actualFrozen float64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT balance,frozen_balance FROM users WHERE id=1`).Scan(&actualBalance, &actualFrozen))
		require.Equal(t, balance, actualBalance)
		require.Equal(t, frozen, actualFrozen)
	}
	assertCode := func(err error, code string) {
		t.Helper()
		var apiErr *sup3.APIError
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, code, apiErr.Code)
	}
	j := assetBillingTestJob()
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET quota=0 WHERE id=2`)
	require.NoError(t, err)
	tooExpensive := assetBillingTestJob()
	tooExpensive.ID, tooExpensive.Billing.Reserved = "job_insufficient", 101
	assertCode(reserve(tooExpensive), "insufficient_balance")
	assertFunds(100, 0)
	for _, unavailable := range []string{
		`UPDATE api_keys SET quota=15,expires_at=NOW()-INTERVAL '1 second' WHERE id=2`,
		`UPDATE api_keys SET expires_at=NULL,status='inactive' WHERE id=2`,
		`UPDATE api_keys SET status='active',group_id=NULL WHERE id=2`,
		`UPDATE api_keys SET group_id=3 WHERE id=2; UPDATE groups SET status='inactive' WHERE id=3`,
	} {
		_, err = db.ExecContext(ctx, unavailable)
		require.NoError(t, err)
		assertCode(reserve(j), "api_key_unavailable")
		assertFunds(100, 0)
	}
	_, err = db.ExecContext(ctx, `UPDATE groups SET status='active' WHERE id=3`)
	require.NoError(t, err)
	require.NoError(t, reserve(j))
	assertFunds(90, 10)
	keyRepo := &apiKeyRepository{client: client, sql: db}
	require.NoError(t, keyRepo.CheckAssetWalletKeyBudget(ctx, 2))
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET quota=10 WHERE id=2`)
	require.NoError(t, err)
	require.ErrorIs(t, keyRepo.CheckAssetWalletKeyBudget(ctx, 2), service.ErrAPIKeyQuotaExhausted)
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET quota=15 WHERE id=2`)
	require.NoError(t, err)
	// The callback itself is idempotent even while the original hold is live.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, ReserveAssetBilling(ctx, tx, j))
	require.NoError(t, tx.Commit())
	assertFunds(90, 10)
	second := assetBillingTestJob()
	second.ID, second.Billing.Reserved = "job_second", 6
	assertCode(reserve(second), "api_key_quota_exceeded")
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET quota=0,rate_limit_5h=15,usage_5h=100,window_5h_start=NOW()-INTERVAL '6 hours' WHERE id=2`)
	require.NoError(t, err)
	assertCode(reserve(second), "api_key_rate_limit_exceeded")
	second.Billing.Reserved = 5
	require.NoError(t, reserve(second)) // expired usage is zero; exact boundary fits.
	assertFunds(85, 15)
	require.ErrorIs(t, keyRepo.CheckAssetWalletKeyBudget(ctx, 2), service.ErrAPIKeyRateLimit5hExceeded)
	second.Billing.Status = "refunded"
	require.NoError(t, settle(second))
	assertFunds(90, 10)
	require.NoError(t, keyRepo.CheckAssetWalletKeyBudget(ctx, 2))
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET quota=15 WHERE id=2`)
	require.NoError(t, err)
	providerCost := 0.6
	j.Billing.Status, j.Billing.Charged, j.Billing.ProviderCostUSD = "settled", 6, &providerCost
	require.NoError(t, settle(j))
	require.NoError(t, settle(j)) // replay has no hold and must not capture again.
	assertFunds(94, 0)
	var quotaUsed, windowUsed, accountUsed, stats float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT quota_used,usage_5h FROM api_keys WHERE id=2`).Scan(&quotaUsed, &windowUsed))
	require.Equal(t, 6.0, quotaUsed)
	require.Equal(t, 6.0, windowUsed)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT (extra->>'quota_used')::numeric FROM accounts WHERE id=4`).Scan(&accountUsed))
	require.Equal(t, 2.0, accountUsed)
	var tokens, images, logs int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT input_tokens+output_tokens+cache_creation_tokens+cache_read_tokens,image_count,
		account_stats_cost*account_rate_multiplier FROM usage_logs WHERE request_id='asset:job_billing'`).Scan(&tokens, &images, &stats))
	require.Zero(t, tokens)
	require.Zero(t, images)
	require.Equal(t, 0.3, stats)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs`).Scan(&logs))
	require.Equal(t, 2, logs)
	third := assetBillingTestJob()
	third.ID, third.Billing.Reserved = "job_deleted", 1
	require.NoError(t, reserve(third))
	third.Billing.Status, third.Billing.Charged = "settled", 2
	assertCode(settle(third), "asset_settlement_exceeds_hold")
	assertFunds(93, 1)
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET deleted_at=NOW() WHERE id=2; UPDATE accounts SET deleted_at=NOW() WHERE id=4`)
	require.NoError(t, err)
	third.Billing.Status, third.Billing.Charged = "refunded", 0
	require.NoError(t, settle(third))
	assertFunds(94, 0)
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET deleted_at=NULL,rate_limit_5h=0 WHERE id=2;
		UPDATE accounts SET deleted_at=NULL,concurrency=1 WHERE id=4; UPDATE users SET concurrency=1 WHERE id=1`)
	require.NoError(t, err)
	var wg sync.WaitGroup
	errorsCh := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			concurrent := assetBillingTestJob()
			concurrent.ID, concurrent.Billing.Reserved = fmt.Sprintf("concurrent_%d", i), 1
			errorsCh <- reserve(concurrent)
		}(i)
	}
	wg.Wait()
	close(errorsCh)
	successes := 0
	for err := range errorsCh {
		if err == nil {
			successes++
		} else {
			assertCode(err, "asset_concurrency_limit")
		}
	}
	require.Equal(t, 1, successes)
	assertFunds(93, 1)
	// Exercise the real Store transaction/fencing integration without making
	// any supplier request. Clean up the preceding concurrency test's hold.
	for i := 0; i < 2; i++ {
		var count int
		id := fmt.Sprintf("concurrent_%d", i)
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sup3_asset_holds WHERE job_id=$1`, id).Scan(&count))
		if count == 1 {
			release := assetBillingTestJob()
			release.ID, release.Billing.Reserved, release.Billing.Status = id, 1, "refunded"
			require.NoError(t, settle(release))
		}
	}
	s := &sup3.Store{DB: db, Reserve: ReserveAssetBilling, Settle: SettleAssetBilling}
	require.NoError(t, s.Init(ctx))
	_, err = db.ExecContext(ctx, `UPDATE api_keys SET quota=0 WHERE id=2; UPDATE accounts SET extra='{}' WHERE id=4`)
	require.NoError(t, err)
	storeJob := assetBillingTestJob()
	storeJob.ID, storeJob.IdempotencyKey, storeJob.Status = "job_store", "store-create-once", "queued"
	storeJob.Billing.Reserved, storeJob.Billing.BaseCost = 3, 2
	storeCtx := sup3.WithWallet(ctx, sup3.Routing{GroupID: 3, Check: func(context.Context, string) error { return nil }})
	_, created, err := s.Create(storeCtx, storeJob)
	require.NoError(t, err)
	require.True(t, created)
	assertFunds(91, 3)
	_, created, err = s.Create(storeCtx, storeJob)
	require.NoError(t, err)
	require.False(t, created)
	claimed, token, err := s.Claim(ctx, storeJob.ID)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	claimed.Status, claimed.DeliveryStatus = "succeeded", "ready"
	require.NoError(t, s.Save(ctx, claimed, token, true))
	assertFunds(91, 0)
	require.Equal(t, "settled", claimed.Billing.Status)
	var holds int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sup3_asset_holds`).Scan(&holds))
	require.Zero(t, holds)
	var cost float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT actual_cost FROM usage_logs WHERE request_id='asset:job_store'`).Scan(&cost))
	require.Equal(t, 3.0, cost)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT quota_used,usage_5h FROM api_keys WHERE id=2`).Scan(&quotaUsed, &windowUsed))
	require.Equal(t, 6.0, quotaUsed)
	require.Equal(t, 6.0, windowUsed)
	var accrued bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT extra ? 'quota_used' FROM accounts WHERE id=4`).Scan(&accrued))
	require.False(t, accrued)
}
