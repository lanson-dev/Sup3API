//go:build unit

package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type assetWalletBudgetRepoStub struct {
	*stubApiKeyRepo
	budgetErr   error
	budgetCalls int
}

func (r *assetWalletBudgetRepoStub) CheckAssetWalletKeyBudget(context.Context, int64) error {
	r.budgetCalls++
	return r.budgetErr
}

func TestAPIKeyAuthAssetWalletSharedBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name, path                 string
		enabled, unlimited, google bool
		identity, simple           bool
		budgetErr                  error
		wantStatus, wantQueries    int
	}{
		{name: "disabled has no query", path: "/v1/responses", budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "unlimited has no query", path: "/v1/responses", enabled: true, unlimited: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "hold exhausts composite quota", path: "/v1/responses", enabled: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 429, wantQueries: 1},
		{name: "hold exhausts five hour window", path: "/v1/chat/completions", enabled: true, budgetErr: service.ErrAPIKeyRateLimit5hExceeded, wantStatus: 429, wantQueries: 1},
		{name: "hold exhausts daily window", path: "/v1/messages", enabled: true, budgetErr: service.ErrAPIKeyRateLimit1dExceeded, wantStatus: 429, wantQueries: 1},
		{name: "hold exhausts weekly window", path: "/v1/messages", enabled: true, budgetErr: service.ErrAPIKeyRateLimit7dExceeded, wantStatus: 429, wantQueries: 1},
		{name: "read fails closed", path: "/v1/responses", enabled: true, budgetErr: errors.New("private database detail"), wantStatus: 503, wantQueries: 1},
		{name: "capacity remains", path: "/v1/responses", enabled: true, wantStatus: 200, wantQueries: 1},
		{name: "asset admission owns its reservation", path: "/v1/assets/jobs", enabled: true, identity: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "usage remains readable", path: "/v1/usage", enabled: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "billing remains readable", path: "/v1/sub2api/billing", enabled: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "image delivery remains readable", path: "/v1/images/tasks/test-task", enabled: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "simple mode unchanged", path: "/v1/responses", enabled: true, simple: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
		{name: "gemini quota", path: "/v1beta/models/gemini:generateContent", enabled: true, google: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 429, wantQueries: 1},
		{name: "gemini window", path: "/v1beta/models/gemini:generateContent", enabled: true, google: true, budgetErr: service.ErrAPIKeyRateLimit5hExceeded, wantStatus: 429, wantQueries: 1},
		{name: "gemini unavailable", path: "/v1beta/models/gemini:generateContent", enabled: true, google: true, budgetErr: errors.New("private database detail"), wantStatus: 503, wantQueries: 1},
		{name: "gemini disabled", path: "/v1beta/models/gemini:generateContent", google: true, budgetErr: service.ErrAPIKeyQuotaExhausted, wantStatus: 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			group := &service.Group{ID: 3, Platform: service.PlatformComposite, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
			key := &service.APIKey{ID: 2, UserID: 1, Key: "test-key", GroupID: &group.ID, Group: group, Status: service.StatusAPIKeyActive,
				User: &service.User{ID: 1, Status: service.StatusActive, Balance: 100}, Quota: 10, RateLimit5h: 10}
			if tt.unlimited {
				key.Quota, key.RateLimit5h = 0, 0
			}
			repo := &assetWalletBudgetRepoStub{stubApiKeyRepo: &stubApiKeyRepo{getByKey: func(context.Context, string) (*service.APIKey, error) {
				clone := *key
				return &clone, nil
			}}, budgetErr: tt.budgetErr}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			if tt.simple {
				cfg.RunMode = config.RunModeSimple
			}
			svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
			if tt.enabled {
				svc.EnableAssetWalletKeyBudgetCheck()
			}
			router := gin.New()
			switch {
			case tt.google:
				router.Use(APIKeyAuthGoogle(svc, cfg))
			case tt.identity:
				router.Use(NewAPIKeyIdentityMiddleware(svc, cfg))
			default:
				router.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(svc, nil, cfg)))
			}
			router.GET(tt.path, func(c *gin.Context) {
				authed, ok := GetAPIKeyFromContext(c)
				require.True(t, ok)
				require.Zero(t, authed.QuotaUsed)
				require.Zero(t, authed.Usage5h)
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Header.Set("x-api-key", "test-key")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, tt.wantStatus, response.Code, response.Body.String())
			require.Equal(t, tt.wantQueries, repo.budgetCalls)
			require.NotContains(t, response.Body.String(), "private database detail")
			if tt.google && tt.wantStatus == 429 {
				require.Contains(t, response.Body.String(), "RESOURCE_EXHAUSTED")
			}
			if tt.budgetErr == service.ErrAPIKeyQuotaExhausted && tt.wantStatus == 429 && strings.Contains(tt.path, "/responses") {
				require.Contains(t, response.Body.String(), "insufficient_quota")
			}
		})
	}
}
