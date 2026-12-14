package sup3

import (
	"context"
	"time"
)

// Each entry is one supplier. Never combine different suppliers' native
// credits or present an incomplete cost as a realized margin.
type ProviderReport struct {
	Provider        string   `json:"provider"`
	Jobs            int64    `json:"jobs"`
	Charged         float64  `json:"charged_usd"`
	Refunded        float64  `json:"refunded_usd"`
	Held            float64  `json:"held_usd"`
	ReportedCredits float64  `json:"reported_credits"`
	UnknownCosts    int64    `json:"unknown_costs"`
	Cost            *float64 `json:"cost_usd"`
	Margin          *float64 `json:"margin_usd"`
}

type BillingReview struct {
	JobID     string    `json:"job_id"`
	OwnerID   int64     `json:"user_id"`
	KeyID     int64     `json:"api_key_id"`
	AccountID int64     `json:"account_id"`
	Reserved  float64   `json:"reserved_usd"`
	CreatedAt time.Time `json:"created_at"`
	Provider  string    `json:"provider"`
	Operation string    `json:"operation"`
	Error     string    `json:"error_code"`
}

func (s *Store) Reviews(ctx context.Context) ([]BillingReview, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT j.id,h.owner_id,h.key_id,h.account_id,h.reserved,j.created_at,
	j.body#>>'{Job,request,provider}',j.body#>>'{Job,request,operation}',COALESCE(j.body#>>'{Job,error,code}','')
	FROM sup3_asset_holds h JOIN sup3_jobs j ON j.id=h.job_id
	WHERE j.body#>>'{Job,billing,status}'='review' ORDER BY j.created_at,j.id LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BillingReview{}
	for rows.Next() {
		var r BillingReview
		if err := rows.Scan(&r.JobID, &r.OwnerID, &r.KeyID, &r.AccountID, &r.Reserved, &r.CreatedAt, &r.Provider, &r.Operation, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) BillingReport(ctx context.Context, from, to time.Time) ([]ProviderReport, error) {
	rows, err := s.DB.QueryContext(ctx, `WITH jobs AS (
	 SELECT body#>>'{Job,request,provider}' AS provider,body#>>'{Job,billing,status}' AS state,
	 (body#>>'{Job,billing,reserved}')::numeric AS reserved,
	 (body#>>'{Job,billing,charged}')::numeric AS charged,
	 (body#>>'{Job,billing,refunded}')::numeric AS refunded,
	 (body#>>'{Job,cost,credits}')::numeric AS credits,
	 (body#>>'{Terms,ProviderCostUSD}')::numeric * (body#>>'{Terms,AccountRateMultiplier}')::numeric AS cost
	 FROM sup3_jobs WHERE created_at >= $1 AND created_at < $2 AND body#>'{Job,billing}' IS NOT NULL
	)
	SELECT provider,COUNT(*),SUM(charged),SUM(refunded),COALESCE(SUM(reserved) FILTER (WHERE state IN ('held','review')),0),
	COALESCE(SUM(credits),0),COUNT(*) FILTER (WHERE cost IS NULL AND state IN ('settled','refunded')),
	CASE WHEN COUNT(*) FILTER (WHERE cost IS NULL AND state IN ('settled','refunded'))=0 THEN COALESCE(SUM(cost) FILTER (WHERE state IN ('settled','refunded')),0) END,
	CASE WHEN COUNT(*) FILTER (WHERE cost IS NULL AND state IN ('settled','refunded'))=0 THEN COALESCE(SUM(charged-cost) FILTER (WHERE state IN ('settled','refunded')),0) END
	FROM jobs GROUP BY provider ORDER BY provider`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProviderReport{}
	for rows.Next() {
		var r ProviderReport
		if err := rows.Scan(&r.Provider, &r.Jobs, &r.Charged, &r.Refunded, &r.Held, &r.ReportedCredits, &r.UnknownCosts, &r.Cost, &r.Margin); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
