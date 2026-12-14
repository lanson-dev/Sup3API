package sup3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

type Engine struct {
	Wallet           bool
	ProviderUnitUSD  map[string]float64
	Store            *Store
	Providers        map[string]Provider
	ResolveProvider  ProviderResolver
	FilterCapability func(context.Context, *Capability) error
	DataDir          string
	DownloadClient   *http.Client
}

func NewEngine(store *Store, dir string, providers ...Provider) *Engine {
	e := &Engine{Store: store, DataDir: dir, Providers: map[string]Provider{}, DownloadClient: assetClient()}
	for _, p := range providers {
		e.Providers[p.Name()] = p
	}
	return e
}
func (e *Engine) Prepare(r *Request) (Price, error) {
	if err := normalizeContract(r); err != nil {
		return Price{}, err
	}
	p, ok := e.Providers[r.Provider]
	if !ok {
		return Price{}, invalid("unknown provider")
	}
	for _, u := range r.Inputs.Images {
		if u != "" {
			if err := validateImageInput(r.Provider, u); err != nil {
				return Price{}, err
			}
		}
	}
	if r.Inputs.ModelURL != "" {
		if err := validRemoteURL(r.Inputs.ModelURL); err != nil {
			return Price{}, err
		}
	}
	return p.Prepare(r)
}
func (e *Engine) Create(ctx context.Context, owner, key int64, idempotency string, r Request) (*Job, bool, error) {
	if len(idempotency) < 8 || len(idempotency) > 128 || strings.TrimSpace(idempotency) != idempotency {
		return nil, false, invalid("Idempotency-Key header must be 8-128 characters")
	}
	if err := normalizeContract(&r); err != nil {
		return nil, false, err
	}
	// Replays must work even after consuming the last dollar, changing prices,
	// retiring a model, or disabling the original provider account.
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, false, err
	}
	inputHash := sha256.Sum256(raw)
	inputID := hex.EncodeToString(inputHash[:])
	if prior, err := e.Store.replay(ctx, owner, key, idempotency, inputID); err != nil || prior != nil {
		return prior, false, err
	}
	if e.Wallet && r.Inputs.JobID == "" {
		routing := RoutingFromContext(ctx)
		routing.AccountLoads = e.Store.accountLoads
		ctx = WithWallet(ctx, routing)
	}
	j, err := e.prepareJob(ctx, owner, key, r)
	if err != nil {
		return nil, false, err
	}
	b, err := json.Marshal(j.Request)
	if err != nil {
		return nil, false, err
	}
	hash := sha256.Sum256(b)
	now := time.Now().UTC()
	j.ID, j.SchemaVersion, j.Status = "job_"+randomID(), SchemaVersion, "queued"
	j.CreatedAt, j.UpdatedAt = now, now
	j.IdempotencyKey, j.RequestHash, j.inputHash = idempotency, hex.EncodeToString(hash[:]), inputID
	j.Steps, j.Artifacts, j.Components = []Step{}, []Artifact{}, map[string]Component{}
	j.Cost, j.DeliveryStatus = j.Quote, "pending"
	j.Cost.Credits, j.Cost.USD, j.Cost.Kind = 0, nil, "pending"
	if j.Billing != nil {
		j.Billing.Status = "held"
	}
	return e.Store.Create(ctx, j)
}

// Both quotes and reservations must resolve a source job with the caller's
// identity and use its original account for model mapping and pricing.
func (e *Engine) prepareJob(ctx context.Context, owner, key int64, r Request) (*Job, error) {
	binding := ""
	resolved := ""
	if r.Inputs.JobID != "" {
		source, err := e.Store.Get(ctx, r.Inputs.JobID, owner, key)
		if err != nil {
			return nil, err
		}
		if source.Status != "succeeded" || len(source.Steps) == 0 {
			return nil, invalid("source job must have succeeded")
		}
		if source.Request.Provider != r.Provider {
			return nil, invalid("cross-provider job references require exporting and hosting a model_url")
		}
		if r.Operation == "animate" && source.Request.Operation != "rig" {
			return nil, invalid("animate requires a rig job")
		}
		if r.Provider == "meshy" && r.Operation == "rig" && !source.Request.Textured() {
			return nil, invalid("Meshy rig requires a textured model")
		}
		binding = source.AccountBinding
		if e.ResolveProvider != nil && binding == "" {
			return nil, invalid("legacy source job requires upstream account reconciliation")
		}
		resolved = source.Steps[len(source.Steps)-1].UpstreamID
	}
	quote, binding, resolvedModel, billing, err := e.prepareAccount(ctx, &r, binding)
	if err != nil {
		return nil, err
	}
	return &Job{OwnerID: owner, KeyID: key, Request: r, Quote: quote, Billing: billing,
		ResolvedInput: resolved, AccountBinding: binding, ResolvedModel: resolvedModel}, nil
}
func apiError(err error) *APIError {
	var a *APIError
	if errors.As(err, &a) {
		return a
	}
	return &APIError{Code: "internal_error", Message: "asset service operation failed", HTTPStatus: 500}
}
func (e *Engine) Start(ctx context.Context) {
	for i := 0; i < 2; i++ {
		go func() {
			timer := time.NewTicker(2 * time.Second)
			defer timer.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
					if err := e.Tick(ctx); err != nil {
						log.Printf("sup3 worker: %s", apiError(err).Code)
					}
				}
			}
		}()
	}
}
func (e *Engine) Tick(ctx context.Context) error {
	j, token, err := e.Store.Claim(ctx, "")
	if err != nil || j == nil {
		return err
	}
	workCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	if err = e.advance(workCtx, j, token); err != nil {
		return err
	}
	return e.Store.Save(ctx, j, token, true)
}
func (e *Engine) advance(ctx context.Context, j *Job, token string) error {
	if j.Status == "submitting" {
		j.Status = "submission_unknown"
		j.Error = &APIError{Code: "submission_unknown", Message: "worker stopped during submission; reconcile upstream before creating another job"}
		j.DeliveryStatus = "unavailable"
		return nil
	}
	if j.Status == "succeeded" && j.DeliveryStatus == "pending" {
		if err := e.download(ctx, j); err != nil {
			j.DeliveryStatus = "failed"
			j.Error = &APIError{Code: "delivery_failed", Message: "generation succeeded; artifact delivery failed, retry delivery without regenerating", Retryable: true}
			return nil
		}
		if !validateOutput(j) {
			j.DeliveryStatus = "failed"
			j.Error = &APIError{Code: "output_requirements_unmet", Message: "generation completed but delivered assets do not meet requested output; see output_validation", HTTPStatus: 422}
			return nil
		}
		j.DeliveryStatus = "ready"
		j.Error = nil
		return nil
	}
	// A missing account or a permanently unrecognized upstream state must
	// not hold customer funds indefinitely without appearing in operator review.
	if j.Billing != nil && time.Since(j.CreatedAt) > 24*time.Hour {
		j.Status, j.DeliveryStatus = "failed", "unavailable"
		j.Error = &APIError{Code: "asset_poll_unconfirmed", Message: "upstream task exceeded the polling window; billing requires review"}
		if len(j.Steps) == 0 {
			j.Error = &APIError{Code: "asset_queue_expired", Message: "job expired before submission"}
		}
		return nil
	}
	p, err := e.jobReadProvider(ctx, j)
	if err != nil {
		j.Error = apiError(err)
		return nil
	}
	if len(j.Steps) == 0 {
		return e.submit(ctx, j, token, stepName(j.Request), "")
	}
	idx := len(j.Steps) - 1
	step := &j.Steps[idx]
	obs, err := p.Poll(ctx, *step)
	if err != nil {
		a := apiError(err)
		j.Error = a
		if !a.Retryable {
			j.Status = "failed"
			j.DeliveryStatus = "unavailable"
			if j.Billing != nil {
				j.Error = &APIError{Code: "asset_poll_unconfirmed", Message: "cannot confirm upstream status; billing requires review"}
			}
		}
		return nil
	}
	if obs.Status == "unknown" {
		j.Error = &APIError{Code: "unknown_upstream_status", Message: "upstream returned an unrecognized task state", Retryable: true}
		return nil
	}
	j.Error = obs.Error
	step.Status = obs.Status
	step.ProviderResult = obs.ProviderResult
	step.Credits = obs.Credits
	j.Progress = obs.Progress
	j.Status = obs.Status
	if j.Request.Provider == "meshy" && j.Request.Operation == "text_to_3d" && j.Request.Textured() {
		if step.Name == "preview" {
			j.Progress = obs.Progress / 2
		} else {
			j.Progress = 50 + obs.Progress/2
		}
	}
	e.updateCost(j)
	if obs.Status == "succeeded" {
		if j.Request.Provider == "meshy" && j.Request.Operation == "text_to_3d" && j.Request.Textured() && step.Name == "preview" {
			return e.submit(ctx, j, token, "refine", step.UpstreamID)
		}
		j.Progress = 100
		j.Artifacts = obs.Artifacts
		if len(j.Artifacts) == 0 {
			j.DeliveryStatus = "failed"
			j.Error = &APIError{Code: "no_artifacts", Message: "upstream succeeded without supported artifacts"}
		} else {
			j.DeliveryStatus = "pending"
		}
	} else if j.Status == "failed" || j.Status == "canceled" {
		j.DeliveryStatus = "unavailable"
	}
	return nil
}
func (e *Engine) submit(ctx context.Context, j *Job, token, stage, previous string) error {
	p, err := e.jobProvider(ctx, j)
	if err != nil {
		return err
	}
	// Commit the intent before the external side effect. Lease recovery cannot
	// distinguish a crashed successful POST from an unsent one, so neither retries.
	j.Status = "submitting"
	if err := e.Store.Save(ctx, j, token, false); err != nil {
		return err
	}
	r := j.Request
	if j.ResolvedModel != "" {
		r.Model = j.ResolvedModel
	}
	r.Inputs.UpstreamID = j.ResolvedInput
	step, err := p.Submit(ctx, r, stage, previous)
	if err != nil {
		j.Error = apiError(err)
		j.Status = "failed"
		if j.Error.Uncertain {
			j.Status = "submission_unknown"
		}
		j.DeliveryStatus = "unavailable"
		return nil
	}
	j.Steps = append(j.Steps, step)
	e.updateCost(j)
	j.Status = "queued"
	j.Error = nil
	return nil
}
func (e *Engine) updateCost(j *Job) {
	total := 0.0
	reported := true
	known := 0
	for _, s := range j.Steps {
		if s.Credits == nil {
			reported = false
		} else {
			total += *s.Credits
			known++
		}
	}
	j.Cost = j.Quote
	j.Cost.USD = nil
	if reported {
		j.Cost.Credits = total
		j.Cost.Kind = "reported"
	} else {
		j.Cost.Credits = total
		j.Cost.Kind = "partially_reported"
	}
	if known == 0 {
		j.Cost.Kind = "pending"
	}
	if j.Request.Provider == "tripo" {
		usd := j.Cost.Credits * 0.01
		j.Cost.USD = &usd
	}
}
func (e *Engine) Mutate(ctx context.Context, id string, owner, key int64, action string) (*Job, error) {
	if _, err := e.Store.Get(ctx, id, owner, key); err != nil {
		return nil, err
	}
	j, token, err := e.Store.Claim(ctx, id)
	if err != nil {
		return nil, err
	}
	if j == nil {
		return nil, &APIError{Code: "job_busy", Message: "job is being processed; retry shortly", HTTPStatus: 409, Retryable: true}
	}
	defer func() {
		if token != "" {
			e.Store.release(ctx, id, token)
		}
	}()
	switch action {
	case "retry-delivery", "refresh-artifacts":
		if j.Status != "succeeded" || (action == "retry-delivery" && j.DeliveryStatus != "failed") {
			return nil, invalid("refresh requires a succeeded job; retry-delivery requires failed delivery")
		}
		p, err := e.jobReadProvider(ctx, j)
		if err != nil {
			return nil, err
		}
		obs, err := p.Poll(ctx, j.Steps[len(j.Steps)-1])
		if err != nil {
			return nil, err
		}
		if obs.Status != "succeeded" || len(obs.Artifacts) == 0 {
			return nil, invalid("upstream produced no supported artifacts")
		}
		j.Artifacts = obs.Artifacts
		j.Components = map[string]Component{}
		j.Steps[len(j.Steps)-1].ProviderResult = obs.ProviderResult
		j.DeliveryStatus = "pending"
		j.OutputValidation = nil
		j.Error = nil
	case "cancel":
		if j.Terminal() {
			return nil, &APIError{Code: "cancel_not_supported", Message: "job is already terminal", HTTPStatus: 409}
		}
		if j.Status == "submitting" {
			return nil, &APIError{Code: "submission_unknown", Message: "submission must be reconciled first", HTTPStatus: 409}
		}
		if len(j.Steps) > 0 {
			p, err := e.jobProvider(ctx, j)
			if err != nil {
				return nil, err
			}
			if err = p.Cancel(ctx, j.Steps[len(j.Steps)-1]); err != nil {
				return nil, err
			}
		}
		j.Status = "canceled"
		j.DeliveryStatus = "unavailable"
	default:
		return nil, invalid("unknown action")
	}
	if err = e.Store.Save(ctx, j, token, true); err != nil {
		return nil, err
	}
	token = ""
	return j, nil
}
