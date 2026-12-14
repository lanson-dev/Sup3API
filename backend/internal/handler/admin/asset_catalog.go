package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
)

func (h *AccountHandler) FilterAssetCapability(ctx context.Context, c *sup3.Capability) error {
	return service.FilterAssetCapability(ctx, h.adminService, c)
}
