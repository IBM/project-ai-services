package podman

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	texttemplate "text/template"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/accelerator"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	deploymenttypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/deployment/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/routes"
	podmanutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/utils/podman"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

// RouteRegistrar creates the private mTLS routes that connect the control plane to a model on a
// remote worker. Register returns the control-plane egress address of the model.
type RouteRegistrar interface {
	Register(ctx context.Context, rt runtime.Runtime, workerName string, componentID uuid.UUID, upstream string) (string, error)
}

// workerCards is the accelerator card state of one worker.
type workerCards struct {
	// lock serializes the card discovery and reservation (a lock that can be waited on with a
	// context). It is only held while the cards are picked, not while the pods start.
	lock chan struct{}

	// mu guards reserved: the cards, per accelerator type, that models that are still starting
	// have been given. The host does not report them as taken until their pods are up, so
	// discovery leaves them out. They are kept per type so that the identifiers of different
	// vendors never collide.
	mu       sync.Mutex
	reserved map[accelerator.Type]map[string]struct{}
}

// PodmanDeployer deploys model pods on a Podman runtime, local or remote over the worker stream.
type PodmanDeployer struct {
	routes RouteRegistrar

	// workers holds the card state per worker name (string -> *workerCards), created on first use.
	workers sync.Map
}

// NewPodmanDeployer creates a new PodmanDeployer. routes registers the private routes of models
// that run on a remote worker.
func NewPodmanDeployer(routes RouteRegistrar) *PodmanDeployer {
	return &PodmanDeployer{routes: routes}
}

// cardsOf returns the card state of the worker.
func (d *PodmanDeployer) cardsOf(workerName string) *workerCards {
	cards, _ := d.workers.LoadOrStore(workerName, &workerCards{
		lock:     make(chan struct{}, 1),
		reserved: map[accelerator.Type]map[string]struct{}{},
	})

	return cards.(*workerCards)
}

// Check verifies that the worker has the accelerator cards all of plans need together. It only
// discovers free cards; Start is what allocates them. Support for another accelerator vendor is
// added where the cards are counted (below) and discovered (podmanutils.FreeAccelerators).
func (d *PodmanDeployer) Check(ctx context.Context, rt runtime.Runtime, plans []*types.LocalPlan) error {
	required := accelerator.Counts{}

	for _, plan := range plans {
		tmpls, err := loadTemplates(plan)
		if err != nil {
			return err
		}

		planRequired, err := requiredCards(ctx, plan.Catalog, tmpls, plan.Values)
		if err != nil {
			return err
		}

		required.Add(planRequired)
	}

	if required.IsEmpty() {
		return nil
	}

	free, err := podmanutils.FreeAccelerators(ctx, rt, required)
	if err != nil {
		return err
	}

	return required.Check(free)
}

// Prepare pulls the container images declared by the provider templates and downloads the model
// weights on the target worker, reusing the application deployment helpers.
func (d *PodmanDeployer) Prepare(ctx context.Context, plan *types.LocalPlan) error {
	tmpls, err := loadTemplates(plan)
	if err != nil {
		return err
	}

	// The tool image is required for the model download container and housekeeping tasks.
	imageSet := map[string]bool{vars.ToolImage: true}
	if err := plan.Catalog.CollectImagesFromTemplates(ctx, tmpls, plan.Values, imageSet); err != nil {
		return fmt.Errorf("failed to collect images for %s/%s: %w", plan.Req.ComponentType, plan.Req.ProviderID, err)
	}

	images := make([]string, 0, len(imageSet))
	for img := range imageSet {
		images = append(images, img)
	}

	logger.InfofCtx(ctx, "Pulling images for model component %s", plan.ComponentID)
	if err := podmanutils.PullImages(ctx, plan.Runtime, images); err != nil {
		return fmt.Errorf("image pull failed: %w", err)
	}

	logger.InfofCtx(ctx, "Downloading model %q for component %s", plan.Req.Model, plan.ComponentID)
	if err := podmanutils.DownloadModels(ctx, plan.Runtime, []string{plan.Req.Model}); err != nil {
		return fmt.Errorf("model download failed: %w", err)
	}

	return nil
}

// Start allocates Spyre cards and AMD GPUs when the provider needs them, starts the pods and returns the
// model server's endpoints.
//
// A model on the local worker is reached at the pod's own address. For a remote worker the pod is
// not reachable from the control plane, so the worker mTLS ingress and control-plane egress routes
// are created and the control-plane egress is returned as Egress.
func (d *PodmanDeployer) Start(ctx context.Context, plan *types.LocalPlan) (types.ModelEndpoints, error) {
	metadata, err := plan.Catalog.LoadComponentRuntimeMetadata(plan.Req.ComponentType, plan.Req.ProviderID)
	if err != nil {
		return types.ModelEndpoints{}, fmt.Errorf("failed to load component metadata: %w", err)
	}

	tmpls, err := loadTemplates(plan)
	if err != nil {
		return types.ModelEndpoints{}, err
	}

	required, err := requiredCards(ctx, plan.Catalog, tmpls, plan.Values)
	if err != nil {
		return types.ModelEndpoints{}, err
	}

	// Models are started concurrently, and a card is only seen as taken once the pod that got it
	// is up. The cards are therefore picked one model at a time and reserved, so two models on the
	// same worker are never given the same PCI addresses, but the pods then start concurrently.
	picked, release, err := d.reserveCards(ctx, plan, required)
	if err != nil {
		return types.ModelEndpoints{}, err
	}
	defer release()

	spyrePool := poolOf(accelerator.Spyre, picked)
	amdPool := poolOf(accelerator.AMD, picked)

	baseDir, err := podmanutils.FetchBaseDir(ctx, plan.Runtime)
	if err != nil {
		return types.ModelEndpoints{}, err
	}

	// Same code path as application components: it handles ordered PodTemplateExecutions, Spyre and
	// AMD GPU env injection, the ai-services.io/template label used by deletion, and endpoint extraction.
	podEndpoints, err := podmanutils.DeployComponentPods(ctx, podmanutils.ComponentPodsParams{
		Runtime:       plan.Runtime,
		ComponentID:   plan.ComponentID,
		ComponentType: plan.Req.ComponentType,
		Values:        plan.Values,
		Metadata:      metadata,
		Templates:     tmpls,
		SpyrePool:     spyrePool,
		AMDGPUPool:    amdPool,
		BaseDir:       baseDir,
	})
	if err != nil {
		return types.ModelEndpoints{}, fmt.Errorf("failed to deploy component pods: %w", err)
	}

	internal, err := internalEndpoint(plan, podEndpoints)
	if err != nil {
		return types.ModelEndpoints{}, err
	}

	return d.routeEndpoints(ctx, plan, internal)
}

// routeEndpoints returns the endpoints of a started model. On the local worker the control plane
// reaches the pod directly. On a remote worker it cannot, so the private routes are created and
// the control-plane egress is the address to use.
func (d *PodmanDeployer) routeEndpoints(ctx context.Context, plan *types.LocalPlan, internal string) (types.ModelEndpoints, error) {
	if routes.IsLocal(plan.WorkerName) {
		return types.ModelEndpoints{Internal: internal, Egress: internal}, nil
	}

	egress, err := d.routes.Register(ctx, plan.Runtime, plan.WorkerName, plan.ComponentID, internal)
	if err != nil {
		return types.ModelEndpoints{}, fmt.Errorf("failed to route model %s on worker %q: %w", plan.ComponentID, plan.WorkerName, err)
	}

	return types.ModelEndpoints{Internal: internal, Egress: egress}, nil
}

// lockCards waits for the accelerator cards of the worker to be free to pick and locks them, and
// returns the function that unlocks them. It gives up when ctx is done, so a deleted or cancelled
// deployment does not wait behind another model picking its cards. On error nothing is locked.
func (d *PodmanDeployer) lockCards(ctx context.Context, workerName string) (func(), error) {
	slot := d.cardsOf(workerName).lock

	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("failed to wait for the accelerator cards of worker %q: %w", workerName, ctx.Err())
	}
}

// loadTemplates loads the provider's pod templates from the plan's runtime-scoped catalog.
func loadTemplates(plan *types.LocalPlan) (map[string]*texttemplate.Template, error) {
	tmpls, err := plan.Catalog.LoadComponentTemplates(plan.Req.ComponentType, plan.Req.ProviderID)
	if err != nil {
		return nil, fmt.Errorf("failed to load component templates: %w", err)
	}

	return tmpls, nil
}

// cardPicker discovers the free cards of one accelerator type on the target host, leaves out the
// reserved ones (taken by a model that is starting, which the host does not report as taken yet)
// and returns the addresses of exactly required of the rest.
type cardPicker func(ctx context.Context, rt runtime.Runtime, required int, reserved map[string]struct{}) ([]string, error)

// cardPickers holds the discovery of every supported accelerator type. Support for another
// accelerator vendor is added here, next to requiredCards and podmanutils.FreeAccelerators.
var cardPickers = map[accelerator.Type]cardPicker{
	accelerator.Spyre: pickSpyreCards,
	accelerator.AMD:   pickAMDGPUs,
}

func pickSpyreCards(ctx context.Context, rt runtime.Runtime, required int, reserved map[string]struct{}) ([]string, error) {
	pool, err := podmanutils.NewSpyreCardPool(ctx, rt, required, reserved)
	if err != nil {
		return nil, fmt.Errorf("spyre card allocation failed: %w", err)
	}

	return pool.Addresses, nil
}

func pickAMDGPUs(ctx context.Context, rt runtime.Runtime, required int, reserved map[string]struct{}) ([]string, error) {
	pool, err := podmanutils.NewAMDGPUPool(ctx, rt, required, reserved)
	if err != nil {
		return nil, fmt.Errorf("AMD GPU allocation failed: %w", err)
	}

	return pool.Addresses, nil
}

// poolOf returns a pool of the addresses picked for the accelerator type, or nil when none were.
func poolOf(t accelerator.Type, picked map[accelerator.Type][]string) *deploymenttypes.AcceleratorPool {
	addresses, ok := picked[t]
	if !ok {
		return nil
	}

	return &deploymenttypes.AcceleratorPool{Type: t, Addresses: addresses}
}

// reserveCards picks the required cards, of every accelerator type, of the plan's worker, that no
// model that is starting has, and reserves them, so that the next model to start does not pick
// them while the host does not report them as taken yet. It returns the picked addresses per type
// (empty for providers that need no cards). Either all the types are reserved or none. The
// returned function releases the reservation and must be called once the pods are deployed (or
// failed to), when the host reports the cards as taken, or free again.
func (d *PodmanDeployer) reserveCards(
	ctx context.Context,
	plan *types.LocalPlan,
	required accelerator.Counts,
) (map[accelerator.Type][]string, func(), error) {
	if required.IsEmpty() {
		return nil, func() {}, nil
	}

	unlock, err := d.lockCards(ctx, plan.WorkerName)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()

	cards := d.cardsOf(plan.WorkerName)
	picked := map[accelerator.Type][]string{}

	release := func() {
		for t, addresses := range picked {
			cards.release(t, addresses)
		}
	}

	for _, t := range slices.Sorted(maps.Keys(required)) {
		if required[t] == 0 {
			continue
		}

		pick, ok := cardPickers[t]
		if !ok {
			release()

			return nil, nil, fmt.Errorf("accelerator type %q is not supported", t)
		}

		logger.InfofCtx(ctx, "Model requires %d %s card(s)", required[t], t)

		addresses, err := pick(ctx, plan.Runtime, required[t], cards.reservedCopy(t))
		if err != nil {
			release()

			return nil, nil, err
		}

		picked[t] = append([]string(nil), addresses...)
		cards.reserve(t, picked[t])
	}

	return picked, release, nil
}

// reservedCopy returns a copy of the reserved cards of the accelerator type.
func (c *workerCards) reservedCopy(t accelerator.Type) map[string]struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()

	return maps.Clone(c.reserved[t])
}

func (c *workerCards) reserve(t accelerator.Type, addresses []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.reserved[t] == nil {
		c.reserved[t] = map[string]struct{}{}
	}

	for _, address := range addresses {
		c.reserved[t][address] = struct{}{}
	}
}

func (c *workerCards) release(t accelerator.Type, addresses []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, address := range addresses {
		delete(c.reserved[t], address)
	}
}

// requiredCards returns the accelerator cards, per type, that the templates need. Support for
// another accelerator vendor is added here.
func requiredCards(
	ctx context.Context,
	provider *catalog.CatalogProvider,
	tmpls map[string]*texttemplate.Template,
	values map[string]any,
) (accelerator.Counts, error) {
	spyre, err := countSpyreCards(ctx, provider, tmpls, values)
	if err != nil {
		return nil, err
	}

	amd, err := countAMDGPUs(ctx, provider, tmpls, values)
	if err != nil {
		return nil, err
	}

	return accelerator.Counts{accelerator.Spyre: spyre, accelerator.AMD: amd}, nil
}

func countSpyreCards(
	ctx context.Context,
	provider *catalog.CatalogProvider,
	tmpls map[string]*texttemplate.Template,
	values map[string]any,
) (int, error) {
	required, err := provider.CollectSpyreCardsFromTemplates(ctx, tmpls, values)
	if err != nil {
		return 0, fmt.Errorf("failed to count required Spyre cards: %w", err)
	}

	return required, nil
}

func countAMDGPUs(
	ctx context.Context,
	provider *catalog.CatalogProvider,
	tmpls map[string]*texttemplate.Template,
	values map[string]any,
) (int, error) {
	required, err := provider.CollectAMDGPUsFromTemplates(ctx, tmpls, values)
	if err != nil {
		return 0, fmt.Errorf("failed to count required AMD GPUs: %w", err)
	}

	return required, nil
}

// internalEndpoint returns the model server's "host:port" as extracted from the container port
// declared by the provider's pod template. The port is deliberately not defaulted: it differs per
// provider (e.g. llm, embedding and reranker listen on different ports), so a template that does
// not declare one is an error rather than a guess that would register an unreachable route.
func internalEndpoint(plan *types.LocalPlan, podEndpoints map[string]any) (string, error) {
	componentType := plan.Req.ComponentType

	if ep, ok := podEndpoints[componentType].(map[string]any); ok {
		host, _ := ep["host"].(string)
		port, _ := ep["port"].(string)
		if host != "" && port != "" {
			return fmt.Sprintf("%s:%s", host, port), nil
		}
	}

	return "", fmt.Errorf("provider %s/%s did not expose a container port in its pod template", componentType, plan.Req.ProviderID)
}
