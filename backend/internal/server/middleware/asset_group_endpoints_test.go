//go:build unit

package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequireGroupAssignmentAssetEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, platform := range []string{"tripo", "meshy", service.PlatformOpenAI, service.PlatformComposite} {
		for _, test := range []struct {
			method, route, path string
			allowed             bool
		}{
			{http.MethodPost, "/v1/messages", "/v1/messages", false},
			{http.MethodPost, "/v1/chat/completions", "/v1/chat/completions", false},
			{http.MethodPost, "/responses", "/responses", false},
			{http.MethodPost, "/v1/responses/*subpath", "/v1/responses/compact", false},
			{http.MethodGet, "/v1/responses", "/v1/responses", false},
			{http.MethodGet, "/responses", "/responses", false},
			{http.MethodPost, "/v1/embeddings", "/v1/embeddings", false},
			{http.MethodPost, "/v1/images/generations", "/v1/images/generations", false},
			{http.MethodPost, "/v1/messages/count_tokens", "/v1/messages/count_tokens", false},
			{http.MethodPost, "/v1/systemone", "/v1/systemone", false},
			{http.MethodPost, "/backend-api/codex/responses", "/backend-api/codex/responses", false},
			{http.MethodPost, "/backend-api/codex/realtime/calls", "/backend-api/codex/realtime/calls", false},
			{http.MethodPost, "/v1beta/models/*modelAction", "/v1beta/models/gemini:generateContent", false},
			{http.MethodPost, "/antigravity/v1/messages", "/antigravity/v1/messages", false},
			{http.MethodPost, "/antigravity/v1beta/models/*modelAction", "/antigravity/v1beta/models/gemini:generateContent", false},
			{http.MethodGet, "/v1/models", "/v1/models?format=codex", true},
			{http.MethodGet, "/models/:model", "/models/model-id", true},
			{http.MethodGet, "/backend-api/codex/models", "/backend-api/codex/models", true},
			{http.MethodGet, "/antigravity/models", "/antigravity/models", true},
			{http.MethodGet, "/v1/usage", "/v1/usage", true},
			{http.MethodGet, "/v1/sub2api/billing", "/v1/sub2api/billing", true},
			{http.MethodPost, "/v1/assets/*path", "/v1/assets/jobs", true},
			{http.MethodGet, "/v1/assets/*path", "/v1/assets/jobs/existing", true},
			{http.MethodPost, "/providers/meshy/*path", "/providers/meshy/openapi/v2/text-to-3d", true},
		} {
			t.Run(platform+" "+test.method+" "+test.path, func(t *testing.T) {
				r := gin.New()
				groupID := int64(1)
				r.Use(func(c *gin.Context) {
					c.Set(string(ContextKeyAPIKey), &service.APIKey{GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: platform}})
					c.Next()
				})
				r.Use(ForcePlatform(service.PlatformAntigravity))
				r.Use(RequireGroupAssignment(nil, AnthropicErrorWriter))
				reached := false
				r.Handle(test.method, test.route, func(c *gin.Context) { reached = true; c.Status(http.StatusOK) })
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, httptest.NewRequest(test.method, test.path, nil))
				allowed := !service.IsAssetPlatform(platform) || test.allowed
				require.Equal(t, allowed, reached)
				if allowed {
					require.Equal(t, http.StatusOK, rec.Code)
				} else {
					require.Equal(t, http.StatusForbidden, rec.Code)
					require.Contains(t, rec.Body.String(), "Asset provider groups cannot use LLM endpoints")
				}
			})
		}
	}
}
