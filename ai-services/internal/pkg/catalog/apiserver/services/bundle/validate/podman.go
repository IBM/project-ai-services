package validate

import (
	"archive/tar"
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"text/template"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	k8syaml "sigs.k8s.io/yaml"
)

// Podman runtime directory constant.
const podmanRuntime = "podman"

// PodmanBundleValidator validates that a bundle archive contains the required
// Podman runtime layout:
//
//	<root>/
//	└── podman/
//	    ├── metadata.yaml     (required: name, version, resources.cpu, resources.memory)
//	    ├── values.yaml       (required)
//	    ├── values.schema.json (required)
//	    └── templates/
//	        └── *.yaml.tmpl   (at least one required)
type PodmanBundleValidator struct{}

// NewPodmanBundleValidator returns a new PodmanBundleValidator.
func NewPodmanBundleValidator() *PodmanBundleValidator {
	return &PodmanBundleValidator{}
}

// Validate checks that the archive contains a valid Podman runtime sub-directory.
// If no podman/ directory is present the validator returns nil early — the bundle
// simply does not target the Podman runtime.
// When podman/ is present, Validate runs two checks in order:
//  1. Structural: all required files must exist.
//  2. Semantic: podman/metadata.yaml is parsed, required fields are validated, and
//     its version is checked against rootVersion (the root metadata.yaml version).
func (v *PodmanBundleValidator) Validate(archiveBytes []byte, topDir, rootVersion string) error {
	found, err := collectPodmanPaths(archiveBytes, topDir)
	if err != nil {
		return err
	}
	if !found.runtimeDirSeen {
		return nil // bundle does not target the Podman runtime
	}

	if err := validatePodmanPaths(found); err != nil {
		return err
	}

	if err := rejectCredentialAnnotation(found.valuesBytes, "podman/values.yaml"); err != nil {
		return err
	}

	if err := validateValuesSchema(found.schemaBytes, "podman/values.schema.json"); err != nil {
		return err
	}

	if err := validatePodmanTemplates(found.templFiles); err != nil {
		return err
	}

	return bundlemetadata.ValidatePodmanMetadata(found.metadataBytes, rootVersion)
}

// podmanPaths tracks the presence of files required by the Podman layout and
// carries the raw bytes of files needed for semantic validation.
// hasSchema and hasTemplFile are derived from schemaBytes and templFiles respectively,
// so they are not stored separately.
type podmanPaths struct {
	runtimeDirSeen bool // set on the first entry under podman/
	hasMetadata    bool
	hasValues      bool
	valuesBytes    []byte            // raw content of podman/values.yaml
	metadataBytes  []byte            // raw content of podman/metadata.yaml
	schemaBytes    []byte            // raw content of podman/values.schema.json; non-nil means present
	templFiles     map[string][]byte // name → raw content of each templates/*.yaml.tmpl; non-empty means present
}

// collectPodmanPaths walks the archive once, records which required Podman paths
// exist, and captures the raw bytes of podman/metadata.yaml.
func collectPodmanPaths(archiveBytes []byte, topDir string) (*podmanPaths, error) {
	found := &podmanPaths{}

	err := scanEntriesWithContent(archiveBytes, nil, func(name string, hdr *tar.Header, content []byte) (bool, error) {
		rel := stripTopDir(name, topDir)
		if !strings.HasPrefix(rel, podmanRuntime+"/") {
			return false, nil
		}
		found.runtimeDirSeen = true
		found.recordEntry(strings.TrimPrefix(rel, podmanRuntime+"/"), hdr, content)

		return false, nil
	})
	if err != nil {
		return nil, err
	}

	return found, nil
}

// recordEntry updates found based on the archive entry sub-path (relative to podman/).
func (found *podmanPaths) recordEntry(sub string, hdr *tar.Header, content []byte) {
	if hdr.Typeflag == tar.TypeDir {
		return
	}
	switch {
	case sub == "metadata.yaml":
		found.hasMetadata = true
		found.metadataBytes = content
	case sub == "values.yaml":
		found.hasValues = true
		found.valuesBytes = content
	case sub == "values.schema.json":
		found.schemaBytes = content
	case strings.HasPrefix(sub, "templates/") && strings.HasSuffix(sub, ".yaml.tmpl"):
		if found.templFiles == nil {
			found.templFiles = make(map[string][]byte)
		}
		found.templFiles[sub] = content
	}
}

// validatePodmanPaths returns a ValidationError when any required Podman path is absent.
func validatePodmanPaths(found *podmanPaths) error {
	missing := collectMissingPodmanFiles(found)
	if len(missing) == 0 {
		return nil
	}

	return &validators.ValidationError{
		Code: http.StatusUnprocessableEntity,
		Message: fmt.Sprintf(
			"podman runtime layout is invalid: missing required file(s): %s",
			strings.Join(missing, ", "),
		),
	}
}

// collectMissingPodmanFiles returns the list of descriptive names for absent required files.
func collectMissingPodmanFiles(found *podmanPaths) []string {
	var missing []string

	if !found.hasMetadata {
		missing = append(missing, "podman/metadata.yaml")
	}
	if !found.hasValues {
		missing = append(missing, "podman/values.yaml")
	}
	if found.schemaBytes == nil {
		missing = append(missing, "podman/values.schema.json")
	}
	if len(found.templFiles) == 0 {
		missing = append(missing, "podman/templates/*.yaml.tmpl (at least one)")
	}

	return missing
}

// validatePodmanTemplates parses each *.yaml.tmpl with text/template (the same
// package the runtime uses) to surface syntax errors, then renders each template
// with nil data (missingkey=zero so all .Field references expand to "") and
// checks the required fields of every ai-services Podman pod spec.
func validatePodmanTemplates(templFiles map[string][]byte) error {
	for path, content := range templFiles {
		// 1. Parse the Go template — catches syntax errors.
		tmpl, err := template.New(path).Option("missingkey=zero").Parse(string(content))
		if err != nil {
			return &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("podman/%s: template syntax error: %s", path, err),
			}
		}

		// 2. Execute with nil data; all .Field references expand to "".
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, nil); err != nil {
			return &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("podman/%s: template execution error: %s", path, err),
			}
		}

		// 3. Unmarshal rendered YAML into a generic map and check required keys.
		var doc map[string]any
		if err := k8syaml.Unmarshal(buf.Bytes(), &doc); err != nil {
			return &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("podman/%s: rendered output is not valid YAML: %s", path, err),
			}
		}

		// doc is nil when the template rendered to empty output (e.g. a
		// conditional-only template gated on an optional value). Skip.
		if doc == nil {
			continue
		}

		if err := checkTemplateSpec(doc, podmanRuntime, path); err != nil {
			return err
		}

		if err := checkReservedRoutes(doc, path); err != nil {
			return err
		}
	}

	return nil
}

// checkReservedRoutes rejects a pod template whose ai-services.io/routes annotation claims a
// route name reserved for the platform (model-gateway, catalog-api, catalog-ui).
func checkReservedRoutes(doc map[string]any, file string) error {
	meta, _ := doc["metadata"].(map[string]any)
	annotations, _ := meta["annotations"].(map[string]any)
	routes, _ := annotations[constants.PodRoutesAnnotationKey].(string)

	if err := proxy.ValidateTenantRoutes(routes); err != nil {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("podman/%s: %s", file, err),
		}
	}

	return nil
}

// Ensure PodmanBundleValidator implements BundleValidator at compile time.
var _ BundleValidator = (*PodmanBundleValidator)(nil)
