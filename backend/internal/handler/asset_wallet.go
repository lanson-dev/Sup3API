package handler

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
)

func (h *GatewayHandler) AssetWalletQuote(ctx context.Context, key *service.APIKey, request sup3.Request, upstreamModel string) (*sup3.Billing, error) {
	if h == nil || h.gatewayService == nil {
		return nil, &sup3.APIError{Code: "asset_billing_unavailable", Message: "asset wallet pricing is unavailable", HTTPStatus: http.StatusServiceUnavailable}
	}
	return h.gatewayService.AssetWalletQuote(ctx, key, request, upstreamModel)
}

func (h *GatewayHandler) AssetWalletCheck(ctx context.Context, key *service.APIKey, provider string) error {
	if h == nil || h.gatewayService == nil {
		return &sup3.APIError{Code: "asset_billing_unavailable", Message: "asset wallet billing is unavailable", HTTPStatus: http.StatusServiceUnavailable}
	}
	return h.gatewayService.AssetWalletCheck(ctx, key, provider)
}

func (h *GatewayHandler) AssetWalletCommitted(ctx context.Context, job *sup3.Job) {
	if h != nil && h.gatewayService != nil {
		h.gatewayService.AssetWalletCommitted(ctx, job)
	}
}
