package sup3

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

func (s *Store) accountLoads(ctx context.Context, ids []int64) (map[int64]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT account_id, COUNT(*) FROM sup3_asset_holds WHERE account_id=ANY($1) GROUP BY account_id`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	loads := make(map[int64]int, len(ids))
	for rows.Next() {
		var id int64
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		loads[id] = n
	}
	return loads, rows.Err()
}

func walletUnavailable() *APIError {
	return &APIError{Code: "asset_billing_unavailable", Message: "asset wallet configuration unavailable", HTTPStatus: 503}
}

func (s *Store) replay(ctx context.Context, owner, key int64, idem, inputHash string) (*Job, error) {
	var body []byte
	err := s.DB.QueryRowContext(ctx, `SELECT body FROM sup3_jobs WHERE owner_id=$1 AND key_id=$2 AND idempotency_key=$3`, owner, key, idem).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j, err := decode(body)
	if err != nil {
		return nil, err
	}
	if j.inputHash == inputHash {
		return j, nil
	}
	// Older jobs and equivalent requests with explicit defaults can still
	// match the normalized request hash in Create.
	return nil, nil
}

func (s *Store) reserveWallet(ctx context.Context, tx *sql.Tx, j *Job) error {
	check := RoutingFromContext(ctx).Check
	if s.Reserve == nil || s.Settle == nil || check == nil {
		return walletUnavailable()
	}
	if err := check(ctx, j.Request.Provider); err != nil {
		return err
	}
	if err := s.Reserve(ctx, tx, j); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sup3_asset_holds(job_id,owner_id,key_id,account_id,reserved) VALUES($1,$2,$3,$4,$5)`,
		j.ID, j.OwnerID, j.KeyID, j.Billing.AccountID, j.Billing.Reserved)
	return err
}

func (s *Store) notifyWallet(ctx context.Context, j *Job) {
	if s.Committed == nil || j.Billing == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.Committed(ctx, j)
}

// A generation is sold per request. Only confirmed successful generation is
// charged. Re-downloads never change billing. A poll failure is not proof
// that the supplier failed the task: keep the hold for reconciliation.
func (s *Store) finishBilling(ctx context.Context, j *Job, token string, release bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var body []byte
	err = tx.QueryRowContext(ctx, `SELECT body FROM sup3_jobs WHERE id=$1 AND lease_token=$2 AND lease_until>now() FOR UPDATE`, j.ID, token).Scan(&body)
	if err != nil {
		return err
	}
	prev, err := decode(body)
	if err != nil {
		return err
	}
	if prev.Billing == nil || prev.Billing.Status != "held" || prev.OwnerID != j.OwnerID || prev.KeyID != j.KeyID || prev.RequestHash != j.RequestHash {
		return errors.New("asset billing state changed")
	}
	b := *prev.Billing
	switch {
	case j.Status == "submission_unknown" || (j.Status == "failed" && j.Error != nil && j.Error.Code == "asset_poll_unconfirmed"):
		b.Status = "review"
		if j.Cost.Kind == "reported" {
			j.Cost.Kind = "partially_reported"
		}
	case j.Status == "succeeded":
		b.Status, b.Charged = "settled", b.Reserved
	default:
		b.Status, b.Refunded = "refunded", b.Reserved
	}
	// When a later submission is ambiguous, the earlier stage's cost alone
	// must never be treated as the final supplier cost.
	if b.Status != "review" {
		if len(j.Steps) == 0 && b.Status == "refunded" {
			b.ProviderCostUSD = new(float64)
		} else if j.Cost.Kind == "reported" && j.Cost.Credits >= 0 && b.ProviderUnitUSD > 0 {
			cost, _ := decimal.NewFromFloat(j.Cost.Credits).Mul(decimal.NewFromFloat(b.ProviderUnitUSD)).Round(8).Float64()
			b.ProviderCostUSD = &cost
		}
	}
	next := *j
	next.Billing = &b
	if b.Status != "review" {
		if err := s.capture(ctx, tx, &next); err != nil {
			return err
		}
	}
	if err := saveJob(ctx, tx, &next, token, release); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	j.Billing = &b
	if b.Status != "review" {
		s.notifyWallet(ctx, j)
	}
	return nil
}

func (s *Store) capture(ctx context.Context, tx *sql.Tx, j *Job) error {
	if s.Settle == nil {
		return walletUnavailable()
	}
	if err := s.Settle(ctx, tx, j); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM sup3_asset_holds WHERE job_id=$1 AND owner_id=$2 AND key_id=$3 AND account_id=$4 AND reserved=$5`, j.ID, j.OwnerID, j.KeyID, j.Billing.AccountID, j.Billing.Reserved)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("missing asset wallet hold")
	}
	return nil
}

func (s *Store) release(ctx context.Context, id, token string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = s.DB.ExecContext(ctx, `UPDATE sup3_jobs SET lease_until=now() WHERE id=$1 AND lease_token=$2 AND lease_until>now()`, id, token)
}

// Reconcile only resolves money for an inactive, uncertain job. It cannot
// create a new upstream task, fabricate artifacts, or charge beyond the hold.
func (s *Store) Reconcile(ctx context.Context, id string, admin int64, charge float64, reason string) (*Billing, error) {
	reason = strings.TrimSpace(reason)
	if admin <= 0 || reason == "" || len(reason) > 1000 || charge < 0 || math.IsNaN(charge) || math.IsInf(charge, 0) || !decimal.NewFromFloat(charge).Equal(decimal.NewFromFloat(charge).Round(8)) {
		return nil, invalid("an operator, a reason and a nonnegative USD charge with at most 8 decimals are required")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var body []byte
	err = tx.QueryRowContext(ctx, `SELECT body FROM sup3_jobs WHERE id=$1 AND NOT active AND lease_until<=now() FOR UPDATE`, id).Scan(&body)
	unavailable := &APIError{Code: "asset_not_in_review", Message: "no idle billing review for this job", HTTPStatus: 409}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, unavailable
	}
	if err != nil {
		return nil, err
	}
	j, err := decode(body)
	if err != nil {
		return nil, err
	}
	b := j.Billing
	if b == nil || b.Status != "review" {
		if b != nil && b.ReviewedBy == admin && b.ReviewReason == reason && b.Charged == charge {
			return b, nil
		}
		return nil, unavailable
	}
	if charge > b.Reserved {
		return nil, invalid("charge exceeds the reserved amount")
	}
	b.ReviewedBy, b.ReviewReason = admin, reason
	b.Charged = charge
	b.Refunded, _ = decimal.NewFromFloat(b.Reserved).Sub(decimal.NewFromFloat(charge)).Float64()
	b.Status = "settled"
	if charge == 0 {
		b.Status = "refunded"
	}
	if err = s.capture(ctx, tx, j); err != nil {
		return nil, err
	}
	j.UpdatedAt = time.Now().UTC()
	body, err = encode(j)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE sup3_jobs SET body=$1 WHERE id=$2`, string(body), id); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyWallet(ctx, j)
	return b, nil
}
