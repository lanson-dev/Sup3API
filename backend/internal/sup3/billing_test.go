package sup3

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func walletFixture(t *testing.T, p Provider) (*Engine, context.Context, *atomic.Int32) {
	t.Helper()
	s := testStore(t)
	e := NewEngine(s, t.TempDir(), p)
	e.Wallet = true
	e.ProviderUnitUSD = map[string]float64{"meshy": 0.01}
	e.ResolveProvider = func(context.Context, string, string) (Provider, string, error) { return p, "23:private", nil }
	s.Reserve = func(ctx context.Context, tx *sql.Tx, j *Job) error { return nil }
	s.Settle = func(ctx context.Context, tx *sql.Tx, j *Job) error { return nil }
	count := &atomic.Int32{}
	s.Committed = func(_ context.Context, j *Job) { count.Add(1) }
	ctx := WithWallet(context.Background(), Routing{
		GroupID: 4,
		Check:   func(context.Context, string) error { return nil },
		Quote: func(context.Context, Request, string) (*Billing, error) {
			return &Billing{Unit: "USD", Status: "estimate", Reserved: 0.45, BillingTerms: BillingTerms{GroupID: 4, RateMultiplier: 1.5, BaseCost: 0.3}}, nil
		},
	})
	e.DownloadClient = &http.Client{Transport: fixtureTransport{fixtureGLB(t)}}
	return e, ctx, count
}

func walletRequest() Request {
	return Request{Provider: "meshy", Operation: "text_to_3d", Inputs: Inputs{Prompt: "clay vase"}}
}

func TestAssetWalletHTTPQuotesReplayAndDelivery(t *testing.T) {
	p := &fakeProvider{}
	e, ctx, count := walletFixture(t, p)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/v1/assets/"+path, strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Idempotency-Key", "repeatable-job")
		e.ServeHTTP(w, r, 1, 2)
		return w
	}
	body := `{"provider":"meshy","operation":"text_to_3d","inputs":{"prompt":"vase"}}`
	w := request("POST", "quotes", body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"reserved":0.45`)
	require.NotContains(t, w.Body.String(), "AccountID")
	require.Zero(t, count.Load())
	w = request("POST", "jobs", body)
	require.Equal(t, 202, w.Code, w.Body.String())
	require.Equal(t, "5", w.Header().Get("Retry-After"))
	var j Job
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &j))
	require.Equal(t, "held", j.Billing.Status)
	for i := 0; i < 4; i++ {
		forceDue(t, e.Store)
		require.NoError(t, e.Tick(context.Background()))
	}
	job, err := e.Store.Get(ctx, j.ID, 1, 2)
	require.NoError(t, err)
	require.Equal(t, "ready", job.DeliveryStatus)
	require.Equal(t, "settled", job.Billing.Status)
	require.Equal(t, 0.45, job.Billing.Charged)
	require.Equal(t, 0.30, *job.Billing.ProviderCostUSD)
	require.Equal(t, int64(23), job.Billing.AccountID)
	require.Equal(t, int32(2), count.Load())
	_, err = e.Mutate(ctx, j.ID, 1, 2, "refresh-artifacts")
	require.NoError(t, err)
	forceDue(t, e.Store)
	require.NoError(t, e.Tick(ctx))
	require.Equal(t, int32(2), count.Load())
	require.Equal(t, int32(2), p.submits.Load())
	e.ResolveProvider = func(context.Context, string, string) (Provider, string, error) {
		return nil, "", errors.New("disabled")
	}
	w = request("POST", "jobs", body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), j.ID)
	require.NotContains(t, w.Body.String(), "private")
	require.NotContains(t, w.Body.String(), "ProviderUnitUSD")
	require.Equal(t, int32(2), count.Load())
	now := time.Now()
	report, err := e.Store.BillingReport(ctx, now.Add(-time.Hour), now.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, report, 1)
	require.Equal(t, .15, *report[0].Margin)
	require.Zero(t, report[0].Held)
}

func TestAssetWalletUnknownRequiresBoundedIdempotentReview(t *testing.T) {
	p := &fakeProvider{ambiguous: true}
	e, ctx, count := walletFixture(t, p)
	j, _, err := e.Create(ctx, 1, 2, "unknown-task", walletRequest())
	require.NoError(t, err)
	require.NoError(t, e.Tick(ctx))
	rows, err := e.Store.Reviews(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, j.ID, rows[0].JobID)
	require.Equal(t, int32(1), count.Load())
	for _, charge := range []float64{-1, 0.46, 0.001000001} {
		_, err = e.Store.Reconcile(ctx, j.ID, 1, charge, "reviewed")
		require.Error(t, err)
	}
	for i := 0; i < 2; i++ {
		b, err := e.Store.Reconcile(ctx, j.ID, 1, .15, "supplier confirmed partial charge")
		require.NoError(t, err)
		require.Equal(t, .30, b.Refunded)
	}
	_, err = e.Store.Reconcile(ctx, j.ID, 1, 0, "different decision")
	require.Error(t, err)
	require.Equal(t, int32(2), count.Load())
	rows, err = e.Store.Reviews(ctx)
	require.NoError(t, err)
	require.Empty(t, rows)
	now := time.Now()
	report, err := e.Store.BillingReport(ctx, now.Add(-time.Hour), now.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, report, 1)
	require.Equal(t, int64(1), report[0].UnknownCosts)
	require.Nil(t, report[0].Margin)
	require.Nil(t, report[0].Cost)
	require.Equal(t, int32(1), p.submits.Load())
}

func TestAssetWalletDerivedQuoteUsesSourceBinding(t *testing.T) {
	e, ctx, _ := walletFixture(t, &fakeProvider{})
	source, _, err := e.Create(ctx, 1, 2, "source-vase", walletRequest())
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		forceDue(t, e.Store)
		require.NoError(t, e.Tick(ctx))
	}
	e.ResolveProvider = func(_ context.Context, provider, binding string) (Provider, string, error) {
		p := NewProvider(provider, "fake")
		if binding == "" {
			binding = "24:new"
		}
		p.ResolveModel = func(string) string {
			if binding == source.AccountBinding {
				return "meshy-6"
			}
			return "meshy-7"
		}
		return p, binding, nil
	}
	routing := RoutingFromContext(ctx)
	quote := routing.Quote
	routing.Quote = func(ctx context.Context, req Request, model string) (*Billing, error) {
		b, err := quote(ctx, req, model)
		if model == "meshy-7" {
			b.Reserved = 2
		}
		return b, err
	}
	ctx = WithWallet(ctx, routing)
	req := Request{Provider: "meshy", Operation: "retexture", Model: "style", Inputs: Inputs{JobID: source.ID, Prompt: "glazed blue"}}
	data, err := json.Marshal(req)
	require.NoError(t, err)
	for _, tc := range []struct {
		key    int64
		status int
	}{{2, 200}, {3, 404}} {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest("POST", "/v1/assets/quotes", strings.NewReader(string(data))).WithContext(ctx), 1, tc.key)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		if tc.status == 200 {
			require.Contains(t, w.Body.String(), `"reserved":0.45`)
			require.Contains(t, w.Body.String(), `"resolved_model":"meshy-6"`)
		}
	}
	j, _, err := e.Create(ctx, 1, 2, "derived-task", req)
	require.NoError(t, err)
	require.Equal(t, source.AccountBinding, j.AccountBinding)
	require.Equal(t, .45, j.Billing.Reserved)
	require.Equal(t, "up-refine", j.ResolvedInput)
}

func TestAssetWalletUnconfirmedRefineDoesNotInventCost(t *testing.T) {
	p := &fakeProvider{}
	e, ctx, _ := walletFixture(t, p)
	j, _, err := e.Create(ctx, 1, 2, "unknown-refine", walletRequest())
	require.NoError(t, err)
	require.NoError(t, e.Tick(ctx))
	p.ambiguous = true
	forceDue(t, e.Store)
	require.NoError(t, e.Tick(ctx))
	job, err := e.Store.Get(ctx, j.ID, 1, 2)
	require.NoError(t, err)
	require.Equal(t, "review", job.Billing.Status)
	require.Equal(t, 20.0, job.Cost.Credits)
	require.Equal(t, "partially_reported", job.Cost.Kind)
	require.Nil(t, job.Billing.ProviderCostUSD)
}

type failedAssetPoll struct {
	*fakeProvider
	unconfirmed bool
}

func (p failedAssetPoll) Poll(context.Context, Step) (Observation, error) {
	if p.unconfirmed {
		return Observation{}, &APIError{Code: "upstream_not_found", HTTPStatus: 404}
	}
	credits := 2.0
	return Observation{Status: "failed", Credits: &credits, Error: &APIError{Code: "upstream_task_failed"}}, nil
}

func TestAssetWalletFailureAndExpiry(t *testing.T) {
	for _, tc := range []struct {
		name, code, billing          string
		queued, expired, unconfirmed bool
	}{
		{"supplier confirmed failure", "upstream_task_failed", "refunded", false, false, false},
		{"cannot poll", "asset_poll_unconfirmed", "review", false, false, true},
		{"expired submitted", "asset_poll_unconfirmed", "review", false, true, false},
		{"expired before submit", "asset_queue_expired", "refunded", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := failedAssetPoll{fakeProvider: &fakeProvider{}, unconfirmed: tc.unconfirmed}
			e, ctx, count := walletFixture(t, p)
			job, _, err := e.Create(ctx, 1, 2, "asset-failure", walletRequest())
			require.NoError(t, err)
			if !tc.queued {
				require.NoError(t, e.Tick(ctx))
			}
			if tc.expired {
				claimed, token, err := e.Store.Claim(ctx, job.ID)
				require.NoError(t, err)
				require.NotNil(t, claimed)
				claimed.CreatedAt = time.Now().Add(-25 * time.Hour)
				require.NoError(t, e.Store.Save(ctx, claimed, token, true))
			}
			forceDue(t, e.Store)
			require.NoError(t, e.Tick(ctx))
			got, err := e.Store.Get(ctx, job.ID, 1, 2)
			require.NoError(t, err)
			require.Equal(t, tc.code, got.Error.Code)
			require.Equal(t, tc.billing, got.Billing.Status)
			require.Zero(t, got.Billing.Charged)
			if tc.billing == "review" {
				require.Equal(t, int32(1), count.Load())
				require.Zero(t, got.Billing.Refunded)
			} else {
				require.Equal(t, int32(2), count.Load())
				require.Equal(t, .45, got.Billing.Refunded)
				if !tc.queued {
					require.Equal(t, .02, *got.Billing.ProviderCostUSD)
				}
			}
		})
	}
}

func TestAssetWalletDeliveryFailureIsNotAnotherGeneration(t *testing.T) {
	p := &fakeProvider{}
	e, ctx, count := walletFixture(t, p)
	req := walletRequest()
	req.Output = &OutputRequirements{Formats: []string{"glb"}, RequiredComponents: []string{"textures"}}
	job, _, err := e.Create(ctx, 1, 2, "delivery-retry", req)
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		forceDue(t, e.Store)
		require.NoError(t, e.Tick(ctx))
	}
	got, err := e.Store.Get(ctx, job.ID, 1, 2)
	require.NoError(t, err)
	require.Equal(t, "failed", got.DeliveryStatus)
	require.Equal(t, "settled", got.Billing.Status)
	require.Equal(t, .45, got.Billing.Charged)
	_, err = e.Mutate(ctx, job.ID, 1, 2, "retry-delivery")
	require.NoError(t, err)
	forceDue(t, e.Store)
	require.NoError(t, e.Tick(ctx))
	require.Equal(t, int32(2), count.Load())
	require.Equal(t, int32(2), p.submits.Load())
}

func TestAssetWalletAdmissionRollbackConcurrentReplayAndCancel(t *testing.T) {
	p := &fakeProvider{}
	e, ctx, count := walletFixture(t, p)
	reserve := e.Store.Reserve
	e.Store.Reserve = func(context.Context, *sql.Tx, *Job) error { return errors.New("declined") }
	_, _, err := e.Create(ctx, 1, 2, "test-quota", walletRequest())
	require.Error(t, err)
	list, err := e.Store.List(ctx, 1, 2)
	require.NoError(t, err)
	require.Empty(t, list)
	e.Store.Reserve = reserve
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := e.Create(ctx, 1, 2, "test-quota", walletRequest()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), count.Load())
	list, err = e.Store.List(ctx, 1, 2)
	require.NoError(t, err)
	require.Len(t, list, 1)
	j := list[0]
	settle := e.Store.Settle
	e.Store.Settle = func(context.Context, *sql.Tx, *Job) error { return errors.New("database failure") }
	_, err = e.Mutate(ctx, j.ID, 1, 2, "cancel")
	require.Error(t, err)
	loaded, err := e.Store.Get(ctx, j.ID, 1, 2)
	require.NoError(t, err)
	require.Equal(t, "held", loaded.Billing.Status)
	require.Equal(t, "queued", loaded.Status)
	loads, err := e.Store.accountLoads(ctx, []int64{23, 24})
	require.NoError(t, err)
	require.Equal(t, map[int64]int{23: 1}, loads)
	e.Store.Settle = settle
	cancelled, err := e.Mutate(ctx, j.ID, 1, 2, "cancel")
	require.NoError(t, err)
	require.Equal(t, "refunded", cancelled.Billing.Status)
	require.Equal(t, .45, cancelled.Billing.Refunded)
	require.NotNil(t, cancelled.Billing.ProviderCostUSD)
	require.Zero(t, *cancelled.Billing.ProviderCostUSD)
	require.Equal(t, int32(2), count.Load())
	require.Zero(t, p.submits.Load())
}

func TestWalletRejectsUnmeteredNativeCreation(t *testing.T) {
	e := NewEngine(nil, t.TempDir(), NewProvider("meshy", "test"))
	e.Wallet = true
	w := nativeRequest(e, "POST", "/providers/meshy/openapi/v2/text-to-3d", `{"prompt":"vase"}`, "", 1, 2)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "asset_wallet_requires_job")
	w = httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest("GET", "/v1/assets/capabilities", nil), 1, 2)
	require.Contains(t, w.Body.String(), `"billing":"wallet"`)
	require.Contains(t, w.Body.String(), `"create_paths":[]`)
}
