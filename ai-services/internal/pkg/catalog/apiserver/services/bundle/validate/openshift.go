package validate

import (
	"archive/tar"
	"fmt"
	"net/http"
	"strings"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"helm.sh/helm/v4/pkg/chart/common"
	chartcommonutil "helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/chart/loader/archive"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/engine"
	k8syaml "sigs.k8s.io/yaml"
)

// OpenShift runtime directory constant.
const openShiftRuntime = "openshift"

// OpenShiftBundleValidator validates that a bundle archive contains the required
// OpenShift runtime layout:
//
//	<root>/
//	└── openshift/
//	    ├── metadata.yaml     (required: name, version, resources.cpu, resources.memory)
//	    ├── Chart.yaml        (required)
//	    ├── values.yaml       (required)
//	    ├── values.schema.json (required)
//	    └── templates/
//	        └── *.yaml        (at least one required)
type OpenShiftBundleValidator struct{}

// NewOpenShiftBundleValidator returns a new OpenShiftBundleValidator.
func NewOpenShiftBundleValidator() *OpenShiftBundleValidator {
	return &OpenShiftBundleValidator{}
}

// Validate checks that the archive contains a valid OpenShift runtime sub-directory.
// If no openshift/ directory is present the validator returns nil early — the bundle
// simply does not target the OpenShift runtime.
// When openshift/ is present, Validate runs two passes over the archive:
//  1. collectOpenShiftPaths — one gzip/tar stream that records structural presence,
//     captures openshift/metadata.yaml and Chart.yaml bytes for semantic checks, and
//     also builds the []*archive.BufferedFile slice needed for Helm loading.
//  2. Helm validation — loads the in-memory file slice (no further archive scan) and
//     validates in two stages:
//     a. chart.Validate() — checks Chart.yaml metadata (apiVersion, name, semver version, type).
//     b. engine.Render()  — renders all templates against default values to surface
//     Go template syntax errors and undefined variable references.
//
// The Chart.yaml version equality check is done inside helmValidateOpenShift after
// loader.LoadFiles populates chrt.Metadata.Version, removing the need for a separate
// ValidateOpenShiftChartVersion YAML decode.
func (v *OpenShiftBundleValidator) Validate(archiveBytes []byte, topDir, rootVersion string) error {
	found, err := collectOpenShiftPaths(archiveBytes, topDir)
	if err != nil {
		return err
	}
	if !found.runtimeDirSeen {
		return nil // bundle does not target the OpenShift runtime
	}

	if err := validateOpenShiftPaths(found); err != nil {
		return err
	}

	if err := rejectCredentialAnnotation(found.valuesBytes, "openshift/values.yaml"); err != nil {
		return err
	}

	if err := validateValuesSchema(found.schemaBytes, "openshift/values.schema.json"); err != nil {
		return err
	}

	// Parse openshift/metadata.yaml and retrieve its version for the three-way check below.
	metaVersion, err := bundlemetadata.ParseAndValidateOpenShiftMetadata(found.metadataBytes)
	if err != nil {
		return err
	}

	// All three versions — root metadata.yaml, openshift/metadata.yaml, and
	// openshift/Chart.yaml — must be identical. helmValidateOpenShift carries out
	// the Chart.yaml check and receives both versions so it can report exactly
	// which pair mismatches.
	return helmValidateOpenShift(found.bufferedFiles, rootVersion, metaVersion)
}

// openShiftPaths tracks the presence of files required by the OpenShift layout,
// carries the raw bytes of openshift/metadata.yaml for semantic validation, and
// accumulates the []*archive.BufferedFile slice used by Helm loading — all
// collected in a single archive scan.
// hasSchema is derived from schemaBytes; hasTemplFile cannot be derived from
// bufferedFiles (which holds all files) so it is kept as an explicit flag.
type openShiftPaths struct {
	runtimeDirSeen bool // set on the first entry under openshift/
	hasMetadata    bool
	hasChart       bool
	hasValues      bool
	hasTemplFile   bool
	valuesBytes    []byte                  // raw content of openshift/values.yaml
	metadataBytes  []byte                  // raw content of openshift/metadata.yaml
	schemaBytes    []byte                  // raw content of openshift/values.schema.json; non-nil means present
	bufferedFiles  []*archive.BufferedFile // all openshift/ files, for loader.LoadFiles
}

// collectOpenShiftPaths walks the archive once, records which required OpenShift paths
// exist, and captures the raw bytes of openshift/metadata.yaml.
func collectOpenShiftPaths(archiveBytes []byte, topDir string) (*openShiftPaths, error) {
	found := &openShiftPaths{}

	err := scanEntriesWithContent(archiveBytes, nil, func(name string, hdr *tar.Header, content []byte) (bool, error) {
		rel := stripTopDir(name, topDir)
		if !strings.HasPrefix(rel, openShiftRuntime+"/") {
			return false, nil
		}
		found.runtimeDirSeen = true
		found.recordEntry(strings.TrimPrefix(rel, openShiftRuntime+"/"), hdr, content)

		return false, nil
	})
	if err != nil {
		return nil, err
	}

	return found, nil
}

// recordEntry updates found based on the archive entry sub-path (relative to openshift/).
// Every regular file is also appended to bufferedFiles for Helm loading.
func (found *openShiftPaths) recordEntry(sub string, hdr *tar.Header, content []byte) {
	if hdr.Typeflag == tar.TypeDir {
		return
	}
	switch {
	case sub == "metadata.yaml":
		found.hasMetadata = true
		found.metadataBytes = content
	case sub == "Chart.yaml":
		found.hasChart = true
	case sub == "values.yaml":
		found.hasValues = true
		found.valuesBytes = content
	case sub == "values.schema.json":
		found.schemaBytes = content
	case strings.HasPrefix(sub, "templates/") && strings.HasSuffix(sub, ".yaml"):
		found.hasTemplFile = true
	}
	// Accumulate every regular file for Helm loading (eliminates collectOpenShiftBufferedFiles).
	found.bufferedFiles = append(found.bufferedFiles, &archive.BufferedFile{Name: sub, Data: content})
}

// validateOpenShiftPaths returns a ValidationError when any required OpenShift path is absent.
func validateOpenShiftPaths(found *openShiftPaths) error {
	missing := collectMissingOpenShiftFiles(found)
	if len(missing) == 0 {
		return nil
	}

	return &validators.ValidationError{
		Code: http.StatusUnprocessableEntity,
		Message: fmt.Sprintf(
			"openshift runtime layout is invalid: missing required file(s): %s",
			strings.Join(missing, ", "),
		),
	}
}

// collectMissingOpenShiftFiles returns the list of descriptive names for absent required files.
func collectMissingOpenShiftFiles(found *openShiftPaths) []string {
	var missing []string

	if !found.hasMetadata {
		missing = append(missing, "openshift/metadata.yaml")
	}
	if !found.hasChart {
		missing = append(missing, "openshift/Chart.yaml")
	}
	if !found.hasValues {
		missing = append(missing, "openshift/values.yaml")
	}
	if found.schemaBytes == nil {
		missing = append(missing, "openshift/values.schema.json")
	}
	if !found.hasTemplFile {
		missing = append(missing, "openshift/templates/*.yaml (at least one)")
	}

	return missing
}

// helmValidateOpenShift loads the provided openshift/ file slice (already collected
// by collectOpenShiftPaths — no further archive scan) as an in-memory Helm chart and
// enforces a three-way version equality check plus two Helm validation stages:
//  1. chart.Validate() — verifies Chart.yaml metadata (apiVersion, name, semver version, type).
//  2. Three-way version check — rootVersion == metaVersion == Chart.yaml version.
//     Each mismatch pair is reported with a precise error message.
//  3. engine.Render()  — renders all templates against the chart's default values to
//     surface Go template syntax errors and undefined variable references.
//
// No filesystem writes are performed.
func helmValidateOpenShift(files []*archive.BufferedFile, rootVersion, metaVersion string) error {
	chrt, err := loader.LoadFiles(files)
	if err != nil {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("openshift Helm chart is invalid: %s", err),
		}
	}

	if err := chrt.Validate(); err != nil {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("openshift Chart.yaml is invalid: %s", err),
		}
	}

	// Three-way version equality: root metadata.yaml == openshift/metadata.yaml == openshift/Chart.yaml.
	// Check each pair independently so the error message names the exact mismatch.
	chartVersion := chrt.Metadata.Version
	if metaVersion != rootVersion {
		return &validators.ValidationError{
			Code: http.StatusUnprocessableEntity,
			Message: fmt.Sprintf(
				"version mismatch: root metadata.yaml has %q but openshift/metadata.yaml has %q",
				rootVersion, metaVersion,
			),
		}
	}
	if chartVersion != rootVersion {
		return &validators.ValidationError{
			Code: http.StatusUnprocessableEntity,
			Message: fmt.Sprintf(
				"version mismatch: root metadata.yaml has %q but openshift/Chart.yaml has %q",
				rootVersion, chartVersion,
			),
		}
	}

	renderVals, err := chartcommonutil.ToRenderValuesWithSchemaValidation(chrt, nil, common.ReleaseOptions{
		Name:      "validation",
		Namespace: "default",
	}, nil, true)
	if err != nil {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("openshift chart values are invalid: %s", err),
		}
	}

	rendered, err := engine.Render(chrt, renderVals)
	if err != nil {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("openshift Helm templates failed to render: %s", err),
		}
	}

	return checkOpenShiftTemplateLabels(rendered)
}

// checkOpenShiftTemplateLabels walks every rendered template YAML and delegates
// the required-field checks to the shared checkTemplateSpec helper.
// requireLabelValue is true because Helm renders {{ .Chart.Name }} to a real
// non-empty string, so an empty value here means the label is genuinely absent.
func checkOpenShiftTemplateLabels(rendered map[string]string) error {
	for file, content := range rendered {
		// Skip NOTES.txt and any non-YAML output Helm may emit.
		if !strings.HasSuffix(file, ".yaml") {
			continue
		}

		var doc map[string]any
		if err := k8syaml.Unmarshal([]byte(content), &doc); err != nil {
			// Helm already validated the render; an unmarshal failure here is
			// unexpected but not fatal for spec checking — skip the file.
			continue
		}

		// doc is nil when the template rendered to empty output (e.g. a
		// conditional-only template gated on an optional value). Skip.
		if doc == nil {
			continue
		}

		path := openShiftRuntime + "/templates"

		// Use only the base filename to avoid the "chartname/templates/" prefix.
		base := file[strings.LastIndex(file, "/")+1:]
		if err := checkTemplateSpec(doc, path, base); err != nil {
			return err
		}
	}

	return nil
}

// Ensure OpenShiftBundleValidator implements BundleValidator at compile time.
var _ BundleValidator = (*OpenShiftBundleValidator)(nil)
