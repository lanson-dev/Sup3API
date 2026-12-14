package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type assetCatalogHTTP struct {
	HTTPUpstream
	body   string
	bodies map[string]string
}

func (h *assetCatalogHTTP) DoWithTLS(r *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	if r.Header.Get("Authorization") != "" {
		panic("provider secret sent to public documentation")
	}
	body := h.body
	if h.bodies != nil {
		body = h.bodies[r.URL.String()]
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestAssetModelCatalogSync(t *testing.T) {
	spec := `{"components":{"schemas":{`
	for i, name := range []string{"TextTo3DRequest", "ImageTo3DRequest", "MultiImageTo3DRequest", "RetextureRequest"} {
		if i > 0 {
			spec += ","
		}
		spec += `"` + name + `":{"properties":{"unrelated_option":{"enum":[1,2]},"ai_model":{"enum":["meshy-7.5","latest"]}}}`
	}
	spec += `}}}`
	for _, platform := range []string{"tripo", "meshy"} {
		t.Run(platform, func(t *testing.T) {
			httpClient := &assetCatalogHTTP{body: spec}
			if platform == "tripo" {
				httpClient.bodies = tripoModelDocumentationFixtures()
			}
			repo := &upstreamModelMetadataRepoStub{}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: httpClient}
			account := &Account{ID: 8, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "private-test-key"}}
			catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
			require.NoError(t, err)
			if platform == "tripo" {
				require.Len(t, catalog.Models, 8)
				require.Contains(t, catalog.Models, "P1-20260311")
				require.Contains(t, catalog.Models, "P2-20260801")
				require.Contains(t, catalog.Models, "v2.5-20260210", "the active rig version is not the retired generation version")
				require.NotContains(t, catalog.Models, "v2.5-20250123")
				require.NotContains(t, catalog.Models, "v9.9-20261214", "ignore navigation and unrelated sections")
				require.ElementsMatch(t, []string{"text_to_3d", "image_to_3d", "multi_image_to_3d"}, catalog.Metadata["P2-20260801"].Operations)
				require.ElementsMatch(t, []string{"text_to_3d", "image_to_3d", "multi_image_to_3d", "retexture"}, catalog.Metadata["v3.0-20250812"].Operations)
			} else {
				require.ElementsMatch(t, []string{"meshy-7.5", "latest"}, catalog.Models)
			}
			require.Equal(t, "official_documentation", catalog.Source)
			require.Equal(t, int64(8), repo.accountID)
			require.NotNil(t, account.GetUpstreamModelMetadataSnapshot())
			require.NotContains(t, catalog.Models, "claude-sonnet-4-5")
			// Invalid/changed documents must not overwrite a previous snapshot.
			repo.updates = nil
			svc.httpUpstream = &assetCatalogHTTP{body: `<html>Not found</html>`}
			_, err = svc.SyncUpstreamModelCatalog(context.Background(), account)
			require.Error(t, err)
			require.Nil(t, repo.updates)
		})
	}
}

func tripoModelDocumentationFixtures() map[string]string {
	return map[string]string{
		tripoModelDocs[0]: "# Models\nNavigation `v9.9-20261214`\n## 3D Generation Models\n" +
			"| Model ID | Description |\n| :-: | :-: |\n" +
			"| `v3.1-20260211` | H3.1 |\n| `v3.0-20250812` | H3.0 |\n" +
			"| `P2-20260801` | P2 |\n| `P1-20260311` | P1 |\n" +
			"> Legacy `v2.5-20250123` was retired on December 1, 2026.\n" +
			"## Image Generation Models\n| `v9.9-20261214` | unrelated |\n",
		tripoModelDocs[1]: "# Texture\n### model\n- **Default:** `v3.5-20260815`\n" +
			"- `v3.5-20260815` — default\n- `v3.0-20250812` — compatibility alias\n" +
			"Legacy `v2.5-20250123` was retired on December 1, 2026.\n" +
			"### texture_prompt\n- `v9.9-20261214` — unrelated\n",
		tripoModelDocs[2]: "# Rig\n### model\n- **Default:** `v1.0-20240301`\n" +
			"- `v1.0-20240301` — biped\n- `v2.5-20260210` — creatures\n" +
			"- `v3.0-20260909` — humanoid\n### rig_type\n- biped\n",
	}
}

func TestTripoModelCatalogPreservesSnapshotOnPartialDocumentationFailure(t *testing.T) {
	for _, source := range tripoModelDocs {
		t.Run(source, func(t *testing.T) {
			fixtures := tripoModelDocumentationFixtures()
			fixtures[source] = "# Changed document\n`v2.5-20250123`"
			repo := &upstreamModelMetadataRepoStub{}
			account := &Account{ID: 8, Platform: "tripo", Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "private-test-key"}}
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Source: "previous", Models: map[string]UpstreamModelMetadata{"P1-20260311": {ID: "P1-20260311"}}})
			svc := &AccountTestService{accountRepo: repo, httpUpstream: &assetCatalogHTTP{bodies: fixtures}}
			_, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
			require.Error(t, err)
			require.Nil(t, repo.updates, "never persist a partially parsed catalog")
			require.Equal(t, "previous", account.GetUpstreamModelMetadataSnapshot().Source)
		})
	}
}
