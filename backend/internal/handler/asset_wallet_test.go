package handler

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/stretchr/testify/require"
)

func TestAssetWalletHandlerFailsClosedWithoutDependencies(t *testing.T) {
	for _, handler := range []*GatewayHandler{nil, {}, {gatewayService: &service.GatewayService{}}} {
		quote, err := handler.AssetWalletQuote(context.Background(), nil, sup3.Request{Provider: "meshy", Operation: "text_to_3d"}, "meshy-7.5")
		require.Nil(t, quote)
		require.Error(t, err)
		require.Equal(t, 503, err.(*sup3.APIError).HTTPStatus)
		err = handler.AssetWalletCheck(context.Background(), nil, "meshy")
		require.Error(t, err)
		require.Equal(t, 503, err.(*sup3.APIError).HTTPStatus)
		handler.AssetWalletCommitted(context.Background(), nil)
	}
}
