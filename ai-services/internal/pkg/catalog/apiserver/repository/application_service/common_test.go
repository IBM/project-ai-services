package applicationservice

import (
	"context"
	"errors"

	"testing"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment"
	modelhelpers "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingDependencyRepo records the dependencies it is asked to add.
type recordingDependencyRepo struct {
	dbrepo.ServiceDependencyRepository

	added []*models.ServiceDependency
}

func (r *recordingDependencyRepo) AddDependency(_ context.Context, dependency *models.ServiceDependency) error {
	r.added = append(r.added, dependency)

	return nil
}

func TestInsertServiceDependencies(t *testing.T) {
	serviceID := uuid.New()
	localID, remoteID := uuid.New(), uuid.New()
	components := map[string]*deployment.ComponentPlan{
		"local":  {PreDeployed: true},
		"remote": {PreDeployed: true, Remote: true},
	}
	ids := map[string]uuid.UUID{"local": localID, "remote": remoteID}

	repo := &recordingDependencyRepo{}
	s := &ApplicationServiceBase{ServiceDependencyRepo: repo}

	require.NoError(t, s.insertServiceDependencies(t.Context(), serviceID, []string{"local", "remote"}, ids, components))

	require.Len(t, repo.added, 2)
	assert.Equal(t, models.ServiceDependency{ServiceID: serviceID, DependencyID: localID, DependencyType: models.DependencyTypeComponent}, *repo.added[0])
	assert.Equal(t, models.ServiceDependency{ServiceID: serviceID, DependencyID: remoteID, DependencyType: models.DependencyTypeConnector}, *repo.added[1],
		"a remote model is linked as the connector it was registered as")
}

func TestCollectDatasourceIDs_SkipsOtherConnectorTypes(t *testing.T) {
	datasource, model := uuid.New(), uuid.New()
	services := []apimodels.Service{
		{Connectors: []apimodels.ConnectorRef{
			{ID: datasource.String(), Type: constants.ConnectorTypeDatasource},
			{ID: model.String(), Type: constants.ConnectorTypeModels},
		}},
		{Connectors: []apimodels.ConnectorRef{
			{ID: datasource.String(), Type: constants.ConnectorTypeDatasource},
		}},
	}

	got := collectDatasourceIDs(t.Context(), services)

	assert.Equal(t, []uuid.UUID{datasource}, got, "only datasources, once each")
}

// dependenciesByService is a ServiceDependencyRepository that answers GetDependenciesByServiceID.
type dependenciesByService struct {
	dbrepo.ServiceDependencyRepository

	deps map[uuid.UUID][]models.ServiceDependency
	err  error
}

func (d *dependenciesByService) GetDependenciesByServiceID(_ context.Context, serviceID uuid.UUID) ([]models.ServiceDependency, error) {
	return d.deps[serviceID], d.err
}

// revokingModels is a ModelManager that records what RevokeGatewayKeys is asked to revoke.
type revokingModels struct {
	deployment.ModelManager

	appID uuid.UUID
	ids   []uuid.UUID
	err   error
	calls int
}

func (r *revokingModels) RevokeGatewayKeys(_ context.Context, applicationID uuid.UUID, ids []uuid.UUID) error {
	r.calls++
	r.appID, r.ids = applicationID, ids

	return r.err
}

func TestCollectDependencyIDs(t *testing.T) {
	svc1, svc2 := uuid.New(), uuid.New()
	shared, component, connector := uuid.New(), uuid.New(), uuid.New()

	repo := &dependenciesByService{deps: map[uuid.UUID][]models.ServiceDependency{
		svc1: {
			{ServiceID: svc1, DependencyID: component, DependencyType: models.DependencyTypeComponent},
			{ServiceID: svc1, DependencyID: shared, DependencyType: models.DependencyTypeConnector},
		},
		svc2: {
			{ServiceID: svc2, DependencyID: shared, DependencyType: models.DependencyTypeConnector},
			{ServiceID: svc2, DependencyID: connector, DependencyType: models.DependencyTypeConnector},
		},
	}}
	s := &ApplicationServiceBase{ServiceDependencyRepo: repo}

	got, err := s.collectDependencyIDs(t.Context(), []models.Service{{ID: svc1}, {ID: svc2}})

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{component, shared, connector}, got, "components and connectors, once each")

	repo.err = errors.New("db down")
	_, err = s.collectDependencyIDs(t.Context(), []models.Service{{ID: svc1}})
	require.ErrorIs(t, err, repo.err)
}

func TestRevokeGatewayKeys(t *testing.T) {
	appID := uuid.New()
	ids := []uuid.UUID{uuid.New(), uuid.New()}

	t.Run("revokes the application's keys through the model manager", func(t *testing.T) {
		models := &revokingModels{}
		s := &ApplicationServiceBase{Models: models}

		require.NoError(t, s.revokeGatewayKeys(t.Context(), appID, ids))

		assert.Equal(t, appID, models.appID)
		assert.Equal(t, ids, models.ids)
	})

	t.Run("a failure is returned", func(t *testing.T) {
		boom := errors.New("gateway down")
		s := &ApplicationServiceBase{Models: &revokingModels{err: boom}}

		require.ErrorIs(t, s.revokeGatewayKeys(t.Context(), appID, ids), boom)
	})

	t.Run("without a model manager there is nothing to revoke", func(t *testing.T) {
		s := &ApplicationServiceBase{}

		require.NoError(t, s.revokeGatewayKeys(t.Context(), appID, ids))
	})
}

func TestCollectServiceParams(t *testing.T) {
	services := []apimodels.Service{
		{CatalogID: "forecast", Params: map[string]any{"table": "sales"}},
		{CatalogID: "digitize", Params: map[string]any{}},
		{CatalogID: "summarize"},
	}

	assert.Equal(t, apimodels.ServiceParams{"forecast": {"table": "sales"}}, collectServiceParams(services))
	assert.Empty(t, collectServiceParams(nil))
}

// componentsByID is a ComponentRepository that answers GetByID.
type componentsByID struct {
	dbrepo.ComponentRepository

	components map[uuid.UUID]*models.Component
	err        error
}

func (c *componentsByID) GetByID(_ context.Context, id uuid.UUID) (*models.Component, error) {
	return c.components[id], c.err
}

func TestLoadServiceComponents(t *testing.T) {
	t.Run("only component dependencies are looked up", func(t *testing.T) {
		connector := uuid.New()
		repo := &componentsByID{err: errors.New("must not be called")}
		s := &ApplicationServiceBase{ComponentRepo: repo}

		got, err := s.loadServiceComponents(t.Context(), []models.ServiceDependency{
			{DependencyID: connector, DependencyType: models.DependencyTypeConnector},
		}, nil)

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("a component that no longer exists is skipped", func(t *testing.T) {
		s := &ApplicationServiceBase{ComponentRepo: &componentsByID{}}

		got, err := s.loadServiceComponents(t.Context(), []models.ServiceDependency{
			{DependencyID: uuid.New(), DependencyType: models.DependencyTypeComponent},
		}, nil)

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("a lookup failure is returned", func(t *testing.T) {
		boom := errors.New("db down")
		s := &ApplicationServiceBase{ComponentRepo: &componentsByID{err: boom}}

		_, err := s.loadServiceComponents(t.Context(), []models.ServiceDependency{
			{DependencyID: uuid.New(), DependencyType: models.DependencyTypeComponent},
		}, nil)

		require.ErrorIs(t, err, boom)
	})

	t.Run("lookup success", func(t *testing.T) {
		id := uuid.New()
		repo := &componentsByID{
			components: map[uuid.UUID]*models.Component{
				id: {
					ID:       id,
					Name:     "my-llm",
					Type:     "llm",
					Provider: "vllm-cpu",
					Status:   models.ComponentStatusRunning,
					Message:  "running",
				},
			},
		}
		// Create a provider
		provider, err := catalog.NewCatalogProvider(nil)
		require.NoError(t, err)

		s := &ApplicationServiceBase{
			ComponentRepo: repo,
			Provider:      provider,
		}

		got, err := s.loadServiceComponents(t.Context(), []models.ServiceDependency{
			{DependencyID: id, DependencyType: models.DependencyTypeComponent},
		}, nil)

		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, id.String(), got[0].ID)
		assert.Equal(t, "my-llm", got[0].Name)
		assert.Equal(t, "llm", got[0].Type)
		assert.Equal(t, "vllm-cpu", got[0].Provider.ID)
		assert.Equal(t, "Running", got[0].Status)
	})
}

func TestResolveComponentType(t *testing.T) {
	s := &ApplicationServiceBase{}

	t.Run("complete metadata is returned as is", func(t *testing.T) {
		metadata := &types.Component{ComponentType: types.ComponentType{ID: "llm", Name: "LLM", ShortName: "LLM"}}

		got, err := s.resolveComponentType("llm", metadata, nil)

		require.NoError(t, err)
		assert.Equal(t, metadata.ComponentType, got)
	})

	t.Run("a missing id falls back to the component's type", func(t *testing.T) {
		metadata := &types.Component{ComponentType: types.ComponentType{Name: "Embedding", ShortName: "Emb"}}

		got, err := s.resolveComponentType("embedding", metadata, nil)

		require.NoError(t, err)
		assert.Equal(t, types.ComponentType{ID: "embedding", Name: "Embedding", ShortName: "Emb"}, got)
	})
}

func TestBuildConnectorResp(t *testing.T) {
	id := uuid.New()
	connector := models.Connector{
		ID:       id,
		Name:     "my-model",
		Type:     constants.ConnectorTypeModels,
		Provider: "openai",
		Status:   models.ConnectorStatusConnected,
		Message:  "ok",
		Metadata: map[string]any{
			constants.MetadataKeyComponentType: "llm",
			constants.MetadataKeyModel:         "gpt-4",
			constants.MetadataKeyParams: map[string]any{
				constants.ParamMaxModelLen:  131072,
				constants.ParamMaxBatchSize: 64,
			},
		},
	}
	componentTypes := map[string]types.ComponentType{
		"llm": {ID: "llm", Name: "Large Language Model", ShortName: "LLM"},
	}

	t.Run("the provider display name is used when known", func(t *testing.T) {
		got := modelhelpers.ToServiceConnectorResp(connector, map[string]string{"remote/openai": "OpenAI"}, componentTypes)

		assert.Equal(t, types.ServiceComponentResp{
			ID:            id.String(),
			Name:          "my-model",
			Type:          constants.ConnectorTypeModels,
			ComponentType: types.ComponentType{ID: "llm", Name: "Large Language Model", ShortName: "LLM"},
			Provider:      types.ProviderInfo{ID: "openai", Name: "OpenAI"},
			Status:        string(models.ConnectorStatusConnected),
			Message:       "ok",
			Metadata:      map[string]any{constants.MetadataKeyModel: "gpt-4"},
		}, got)
	})

	t.Run("an unknown provider falls back to its id", func(t *testing.T) {
		got := modelhelpers.ToServiceConnectorResp(connector, map[string]string{}, componentTypes)

		assert.Equal(t, types.ProviderInfo{ID: "openai", Name: "openai"}, got.Provider)
	})
}

type mockConnectorRepo struct {
	dbrepo.ConnectorRepository
	getByIDsFunc func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error)
}

func (m *mockConnectorRepo) GetByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
	if m.getByIDsFunc != nil {
		return m.getByIDsFunc(ctx, ids)
	}
	return nil, nil
}

func TestLoadServiceConnectors(t *testing.T) {
	provider, err := catalog.NewCatalogProvider(nil)
	require.NoError(t, err)

	providers := map[string]string{"remote/openai": "OpenAI"}
	componentTypes := map[string]types.ComponentType{
		"llm": {ID: "llm", Name: "Large Language Model", ShortName: "LLM"},
	}

	t.Run("no connector IDs (empty dependencies)", func(t *testing.T) {
		s := &ApplicationServiceBase{Provider: provider}
		got, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{}, providers, componentTypes)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("no connector IDs (only component dependencies)", func(t *testing.T) {
		s := &ApplicationServiceBase{Provider: provider}
		got, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{
			{DependencyID: uuid.New(), DependencyType: models.DependencyTypeComponent},
		}, providers, componentTypes)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("a missing connector / connector repo is nil", func(t *testing.T) {
		s := &ApplicationServiceBase{Provider: provider, ConnectorRepo: nil}
		got, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{
			{DependencyID: uuid.New(), DependencyType: models.DependencyTypeConnector},
		}, providers, componentTypes)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("lookup success", func(t *testing.T) {
		id := uuid.New()
		mockRepo := &mockConnectorRepo{
			getByIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
				return map[uuid.UUID]models.Connector{
					id: {
						ID:       id,
						Type:     constants.ConnectorTypeModels,
						Name:     "openai-connector",
						Provider: "openai",
						Status:   models.ConnectorStatusConnected,
						Message:  "ok",
						Metadata: map[string]any{
							constants.MetadataKeyComponentType: "llm",
						},
					},
				}, nil
			},
		}

		s := &ApplicationServiceBase{Provider: provider, ConnectorRepo: mockRepo}
		got, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{
			{DependencyID: id, DependencyType: models.DependencyTypeConnector},
		}, providers, componentTypes)

		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, types.ServiceComponentResp{
			ID:            id.String(),
			Name:          "openai-connector",
			Type:          constants.ConnectorTypeModels,
			ComponentType: types.ComponentType{ID: "llm", Name: "Large Language Model", ShortName: "LLM"},
			Provider:      types.ProviderInfo{ID: "openai", Name: "OpenAI"},
			Status:        "connected",
			Message:       "ok",
		}, got[0])
	})

	t.Run("connector missing from database (skipped)", func(t *testing.T) {
		mockRepo := &mockConnectorRepo{
			getByIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
				return map[uuid.UUID]models.Connector{}, nil
			},
		}

		s := &ApplicationServiceBase{Provider: provider, ConnectorRepo: mockRepo}
		got, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{
			{DependencyID: uuid.New(), DependencyType: models.DependencyTypeConnector},
		}, providers, componentTypes)

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("connector of wrong type is skipped", func(t *testing.T) {
		id := uuid.New()
		mockRepo := &mockConnectorRepo{
			getByIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
				return map[uuid.UUID]models.Connector{
					id: {
						ID:       id,
						Type:     "datasource", // not "models"
						Name:     "datasource-connector",
						Provider: "opensearch",
						Status:   models.ConnectorStatusConnected,
					},
				}, nil
			},
		}

		s := &ApplicationServiceBase{Provider: provider, ConnectorRepo: mockRepo}
		got, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{
			{DependencyID: id, DependencyType: models.DependencyTypeConnector},
		}, providers, componentTypes)

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("database error is returned", func(t *testing.T) {
		boom := errors.New("database lookup failed")
		mockRepo := &mockConnectorRepo{
			getByIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
				return nil, boom
			},
		}

		s := &ApplicationServiceBase{Provider: provider, ConnectorRepo: mockRepo}
		_, err := s.loadServiceConnectors(t.Context(), []models.ServiceDependency{
			{DependencyID: uuid.New(), DependencyType: models.DependencyTypeConnector},
		}, providers, componentTypes)

		require.ErrorIs(t, err, boom)
	})
}

func TestLoadApplicationServices(t *testing.T) {
	provider, err := catalog.NewCatalogProvider(nil)
	require.NoError(t, err)

	svcID := uuid.New()
	connID := uuid.New()

	depRepo := &dependenciesByService{
		deps: map[uuid.UUID][]models.ServiceDependency{
			svcID: {
				{ServiceID: svcID, DependencyID: connID, DependencyType: models.DependencyTypeConnector},
			},
		},
	}

	connectorRepo := &mockConnectorRepo{
		getByIDsFunc: func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
			return map[uuid.UUID]models.Connector{
				connID: {
					ID:       connID,
					Type:     constants.ConnectorTypeModels,
					Name:     "my-model-connector",
					Provider: "openai",
					Status:   models.ConnectorStatusConnected,
					Message:  "ok",
					Metadata: map[string]any{
						constants.MetadataKeyComponentType: "llm",
					},
				},
			}, nil
		},
	}

	compRepo := &componentsByID{components: map[uuid.UUID]*models.Component{}}

	s := &ApplicationServiceBase{
		Provider:              provider,
		ServiceDependencyRepo: depRepo,
		ConnectorRepo:         connectorRepo,
		ComponentRepo:         compRepo,
	}

	services := []models.Service{
		{
			ID:        svcID,
			CatalogID: "forecast",
			Status:    models.ServiceStatusRunning,
			Version:   "v1",
		},
	}

	got, err := s.loadApplicationServices(t.Context(), services)
	require.NoError(t, err)
	require.Len(t, got, 1)

	appSvc := got[0]
	assert.Equal(t, svcID.String(), appSvc.ID)
	assert.Equal(t, "forecast", appSvc.CatalogID)
	require.Len(t, appSvc.Connectors, 1)
	assert.Equal(t, "my-model-connector", appSvc.Connectors[0].Name)
	assert.Equal(t, "connected", appSvc.Connectors[0].Status)
}
