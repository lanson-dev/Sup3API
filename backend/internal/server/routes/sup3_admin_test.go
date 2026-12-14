package routes

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSup3BillingAdminGuards(t *testing.T) {
	r := gin.New()
	admin := r.Group("/api/v1/admin", func(c *gin.Context) {
		if c.GetHeader("Test-Admin") == "" {
			c.AbortWithStatus(401)
			return
		}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	})
	registerAssetBillingAdmin(admin, func(c *gin.Context) {
		if c.GetHeader("Test-Step-Up") == "" {
			c.AbortWithStatus(403)
		}
	}, &sup3.Store{})
	for _, tc := range []struct {
		method, path, body string
		auth, verified     bool
		status             int
	}{
		{"GET", "/review", "", false, false, 401},
		{"GET", "/report", "", false, false, 401},
		{"POST", "/review/job_x", "{}", false, false, 401},
		{"POST", "/review/job_x", "{}", true, false, 403},
		{"POST", "/review/job_x", `{"reason":"missing charge"}`, true, true, 400},
		{"POST", "/review/job_x", `{"charge_usd":0.1,"reason":"  "}`, true, true, 400},
		{"POST", "/review/job_x", `{"charge_usd":-1,"reason":"no"}`, true, true, 400},
		{"POST", "/review/job_x", `{"charge_usd":0,"reason":"no","admin":9}`, true, true, 400},
		{"POST", "/review/job_x", `{"charge_usd":0,"reason":"no"} {}`, true, true, 400},
		{"GET", "/report?from=wrong", "", true, false, 400},
		{"GET", "/report?from=2024-01-01T00:00:00Z&to=2026-01-01T00:00:00Z", "", true, false, 400},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/admin/assets/billing"+tc.path, strings.NewReader(tc.body))
		if tc.auth {
			req.Header.Set("Test-Admin", "1")
		}
		if tc.verified {
			req.Header.Set("Test-Step-Up", "1")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, tc.path, tc.body)
		if tc.auth {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
	}
}
