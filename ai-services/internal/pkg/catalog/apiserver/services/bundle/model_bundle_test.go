package bundle

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	catalogtypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testModelsYAML = "- id: m1\n  name: Model One\n  default_profile: compact\n  profiles:\n    - compact\n    - standard\n"

	testProfilesYAML = "- id: compact\n  name: Compact\n  params:\n    resources:\n      memory: 1024\n" +
		"- id: standard\n  name: Standard\n  params:\n    resources:\n      memory: 2048\n"
)

// modelBundleMetaYAML returns a component metadata.yaml that declares category: models.
func modelBundleMetaYAML(id, componentType, version string) string {
	return componentMetaYAML(id, componentType, version) +
		"category: models\nlitellm:\n  provider: hosted_vllm\n  model_mode: chat\n  api_base_path: /v1\n"
}

// modelBundleArchive builds a model component archive. Entries override the defaults, and an
// entry with an empty value is dropped.
func modelBundleArchive(t *testing.T, override map[string]string) []byte {
	t.Helper()

	entries := map[string]string{
		"metadata.yaml": modelBundleMetaYAML("my-provider", "llm", "2.0.0"),
		"models.yaml":   testModelsYAML,
		"profiles.yaml": testProfilesYAML,
	}
	for name, content := range override {
		if content == "" {
			delete(entries, name)

			continue
		}
		entries[name] = content
	}

	return buildArchive(t, entries, true)
}

func existingModelBundleRecord() *BundleResponse {
	return &BundleResponse{
		ID:          uuid.New().String(),
		Name:        "my-provider",
		Status:      "active",
		CatalogType: bundlemetadata.CatalogTypeComponent,
		CatalogID:   "llm--my-provider",
		Version:     "1.0.0",
	}
}

// replaceCatalog is a catalog in which a service recommends model m1 with profile compact from
// llm--my-provider, so replacing that provider is guarded.
func replaceCatalog() *mockCatalogProvider {
	return &mockCatalogProvider{
		listServices: servicesRecommending("llm", "my-provider", catalogtypes.ModelRecommendation{Model: "m1", Profile: "compact"}),
	}
}

func TestValidateBundle_ModelBundle(t *testing.T) {
	svc := NewBundleService(&mockBundleRepo{}, nil, nil, nil)

	t.Run("valid model bundle", func(t *testing.T) {
		raw, err := svc.ValidateBundle(context.Background(), bytes.NewReader(modelBundleArchive(t, nil)))
		require.NoError(t, err)
		result, ok := raw.(*BundleValidationResult)
		require.True(t, ok)
		assert.True(t, result.Valid)
		assert.Equal(t, "llm--my-provider", result.CatalogID)
	})

	t.Run("missing profiles.yaml", func(t *testing.T) {
		_, err := svc.ValidateBundle(context.Background(), bytes.NewReader(modelBundleArchive(t, map[string]string{"profiles.yaml": ""})))
		assertValidationError(t, err, http.StatusUnprocessableEntity, "must contain 'profiles.yaml'")
	})

	t.Run("model lists an undefined profile", func(t *testing.T) {
		undefinedProfile := "- id: m1\n  name: Model One\n  default_profile: compact\n  profiles:\n    - compact\n    - ghost\n"
		_, err := svc.ValidateBundle(context.Background(), bytes.NewReader(modelBundleArchive(t, map[string]string{"models.yaml": undefinedProfile})))
		assertValidationError(t, err, http.StatusUnprocessableEntity, "'ghost' which is not defined")
	})
}

// TestReplaceBundle_ModelBundleGuard drives ReplaceBundle through the real validateArchive and the
// service-recommendation guard together.
func TestReplaceBundle_ModelBundleGuard(t *testing.T) {
	// A replacement that passes the guard stops at the processing update, before any file is
	// extracted, so the test never touches the bundle storage root.
	stopAtProcessing := errStopAtProcessing{}
	var processingCalls int
	repo := &mockBundleRepo{
		update: func(_ context.Context, _ uuid.UUID, upd models.BundleUpdate) error {
			if upd.Status != nil && *upd.Status == models.BundleStatusProcessing {
				processingCalls++

				return stopAtProcessing
			}

			return nil
		},
	}
	svcRepo, compRepo := noRunningInstances()

	replace := func(t *testing.T, archive []byte) error {
		t.Helper()
		processingCalls = 0
		svc := NewBundleService(repo, svcRepo, compRepo, replaceCatalog())

		_, err := svc.ReplaceBundle(context.Background(), existingModelBundleRecord(), bytes.NewReader(archive), "admin")

		return err
	}

	t.Run("replaced by a bundle that drops category: models returns 409", func(t *testing.T) {
		meta := componentMetaYAML("my-provider", "llm", "2.0.0")
		err := replace(t, modelBundleArchive(t, map[string]string{"metadata.yaml": meta, "models.yaml": "", "profiles.yaml": ""}))
		assertValidationError(t, err, http.StatusConflict, `recommends model "m1"`)
		assert.Zero(t, processingCalls, "the row must not be touched when the guard rejects")
	})

	t.Run("replacement dropping the recommended model returns 409", func(t *testing.T) {
		other := "- id: other\n  name: Other\n  default_profile: compact\n  profiles:\n    - compact\n"
		err := replace(t, modelBundleArchive(t, map[string]string{"models.yaml": other}))
		assertValidationError(t, err, http.StatusConflict, `recommends model "m1"`)
		assert.Zero(t, processingCalls)
	})

	t.Run("replacement dropping the recommended profile returns 409", func(t *testing.T) {
		noCompact := "- id: m1\n  name: Model One\n  default_profile: standard\n  profiles:\n    - standard\n"
		err := replace(t, modelBundleArchive(t, map[string]string{"models.yaml": noCompact}))
		assertValidationError(t, err, http.StatusConflict, `recommends profile "compact"`)
		assert.Zero(t, processingCalls)
	})

	t.Run("replacement keeping the recommendation passes the guard", func(t *testing.T) {
		err := replace(t, modelBundleArchive(t, nil))
		require.ErrorIs(t, err, stopAtProcessing)
		assert.Equal(t, 1, processingCalls)
	})
}

// errStopAtProcessing ends ReplaceBundle at the mark-processing step.
type errStopAtProcessing struct{}

func (errStopAtProcessing) Error() string { return "stop at processing" }

func TestCheckComponentTypeNames_ListComponentsError(t *testing.T) {
	svc := &bundleService{catalog: &mockCatalogProvider{
		listComponents: func() ([]catalogtypes.Component, error) { return nil, assert.AnError },
	}}

	t.Run("names set returns a plain error", func(t *testing.T) {
		err := svc.checkComponentTypeNames(catalogtypes.ComponentType{ID: "llm", Name: "LLM"})
		require.ErrorIs(t, err, assert.AnError)
		assert.Contains(t, err.Error(), "component type check failed")

		var valErr *validators.ValidationError
		assert.False(t, assertIsValidationError(err, &valErr), "a catalog failure is not the uploader's mistake")
	})

	t.Run("id only never lists components", func(t *testing.T) {
		require.NoError(t, svc.checkComponentTypeNames(catalogtypes.ComponentType{ID: "llm"}))
	})
}
