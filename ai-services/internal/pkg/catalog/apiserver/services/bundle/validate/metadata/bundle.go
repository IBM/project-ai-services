// Package bundlemetadata defines the metadata types, catalog-type constants, and
// YAML decode/validation helpers for catalog bundle archives.
// It is intentionally free of any dependency on the parent validate package so
// that both can import this package without cycles.
package bundlemetadata

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/unicode/norm"
)

// maxCertifiedByLen is the maximum number of characters allowed in certified_by.
const maxCertifiedByLen = 64

// The bundle id and version become part of an on-disk directory name
// (<catalog_id>-<version>), so they are restricted to a single safe path element:
// no path separators, no leading dot and no whitespace.
var (
	// idPattern allows letters, digits, '.', '_' and '-' (e.g. "db2_for_i", "llm--my-provider").
	idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	// versionPattern additionally allows '+' for semver build metadata (e.g. "1.0.0+build.5").
	versionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// Catalog type constants shared across the bundle pipeline.
const (
	CatalogTypeService   = "service"
	CatalogTypeComponent = "component"
)

// ServiceMetadataYAML is the decode target for a service bundle's root metadata.yaml.
// It only exposes fields that are valid for type=service.
type ServiceMetadataYAML struct {
	ID           string                       `yaml:"id"`
	Type         string                       `yaml:"type"`
	Name         string                       `yaml:"name"`
	Description  string                       `yaml:"description"`
	Version      string                       `yaml:"version"`
	CertifiedBy  string                       `yaml:"certified_by"`
	Standalone   *bool                        `yaml:"standalone"` // pointer — distinguishes absent from false
	Dependencies []MetadataDep                `yaml:"dependencies"`
	Models       []types.ServiceModelContract `yaml:"models,omitempty"`
	About        []any                        `yaml:"about"`
}

// ComponentMetadataYAML is the decode target for a component bundle's root metadata.yaml.
// It only exposes fields that are valid for type=component.
type ComponentMetadataYAML struct {
	ID            string               `yaml:"id"`
	Type          string               `yaml:"type"`
	Name          string               `yaml:"name"`
	Description   string               `yaml:"description"`
	Version       string               `yaml:"version"`
	CertifiedBy   string               `yaml:"certified_by"`
	ComponentType types.ComponentType  `yaml:"component_type"`
	Category      string               `yaml:"category,omitempty"`
	LiteLLM       *types.LiteLLMConfig `yaml:"litellm,omitempty"`
	Default       bool                 `yaml:"default,omitempty"`
}

// MetadataDep is a single entry in the dependencies list.
type MetadataDep struct {
	ID string `yaml:"id"`
}

// typeProbe is the minimal decode target used to read just the `type` field
// so ParseRootMetadata can choose the correct typed struct for the second decode.
type typeProbe struct {
	Type string `yaml:"type"`
}

// ParseRootMetadata decodes raw YAML bytes and validates all required fields.
// It returns either a *ServiceMetadataYAML or *ComponentMetadataYAML depending
// on the `type` field, ensuring each typed struct only exposes its own fields.
//
// Required for all types:   id, type, version, name, description.
// Required for service:     standalone, about.
// Required for component:   component_type.
//
// Returns *validators.ValidationError{Code:400} on parse failure and
// *validators.ValidationError{Code:422} for missing/invalid fields or unknown type.
func ParseRootMetadata(data []byte) (any, error) {
	var probe typeProbe
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return nil, validators.BadRequest("failed to parse metadata.yaml: %s", err)
	}

	switch probe.Type {
	case CatalogTypeService:
		return parseServiceMetadataYAML(data)
	case CatalogTypeComponent:
		return parseComponentMetadataYAML(data)
	case "":
		return nil, validators.Unprocessable("metadata.yaml: 'type' is required")
	default:
		return nil, validators.Unprocessable("metadata.yaml: unsupported type %q (expected %q or %q)", probe.Type, CatalogTypeService, CatalogTypeComponent)
	}
}

func parseServiceMetadataYAML(data []byte) (*ServiceMetadataYAML, error) {
	var m ServiceMetadataYAML
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, validators.BadRequest("failed to parse metadata.yaml: %s", err)
	}
	if err := validateCommonFields(m.ID, m.Type, m.Version, m.Name, m.Description); err != nil {
		return nil, err
	}
	if err := validateCertifiedBy(m.CertifiedBy); err != nil {
		return nil, err
	}
	if m.Standalone == nil {
		return nil, validators.Unprocessable("metadata.yaml: 'standalone' is required for type=service")
	}
	if len(m.About) == 0 {
		return nil, validators.Unprocessable("metadata.yaml: 'about' is required for type=service")
	}

	return &m, nil
}

func parseComponentMetadataYAML(data []byte) (*ComponentMetadataYAML, error) {
	var m ComponentMetadataYAML
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, validators.BadRequest("failed to parse metadata.yaml: %s", err)
	}
	if err := validateCommonFields(m.ID, m.Type, m.Version, m.Name, m.Description); err != nil {
		return nil, err
	}
	if err := validateCertifiedBy(m.CertifiedBy); err != nil {
		return nil, err
	}
	if m.ComponentType.ID == "" {
		return nil, validators.Unprocessable("metadata.yaml: 'component_type' is required for type=component")
	}
	if err := validateComponentPlatformFields(&m); err != nil {
		return nil, err
	}

	return &m, nil
}

// validateComponentPlatformFields rejects fields that only the platform may set. An uploaded
// bundle must not claim to be the default provider of its component type. Any component type and
// category is allowed; only the "models" category triggers extra validation (see
// validate.ValidateModelComponent). The component_type 'name' and 'short_name' may be given, but
// must agree with the catalog's existing component type (checked when the bundle is validated
// against the catalog, as this package has no access to it).
func validateComponentPlatformFields(m *ComponentMetadataYAML) error {
	if m.Default {
		return validators.Unprocessable("metadata.yaml: 'default' must not be set to true for an uploaded component")
	}

	return nil
}

// validateCertifiedBy returns a ValidationError when certified_by contains characters
// outside the allow-list (letters, digits, space and . , & ' - _ ( )), contains
// Unicode compatibility characters (e.g. full-width letters), equals "IBM" (ignoring
// case, spaces and punctuation), exceeds maxCertifiedByLen characters, or contains
// leading, trailing or repeated spaces.
// The catalog serves the raw metadata.yaml value, so the value is rejected rather than
// cleaned: the validated value is always the served value.
func validateCertifiedBy(certifiedBy string) error {
	// Step 1: reject any character outside the allow-list (e.g. zero-width space, bidi
	// controls, newlines). This runs first so that inputs with outright invalid characters
	// always produce an "unsupported character" error rather than a secondary one.
	for _, r := range certifiedBy {
		if !isAllowedCertifiedByRune(r) {
			return validators.Unprocessable("metadata.yaml: 'certified_by' contains an unsupported character %q (allowed: letters, digits, space and . , & ' - _ ( ))", r)
		}
	}

	// Step 2: reject Unicode compatibility characters (e.g. full-width "Ａ").
	// isAllowedCertifiedByRune permits any Unicode letter, so full-width letters pass step 1;
	// NFKC normalization collapses them and the inequality detects the difference.
	// Special case: if the normalized form is the reserved name "IBM", report that error
	// instead so that full-width "ＩＢＭ" produces the same message as plain "IBM".
	nfkc := norm.NFKC.String(certifiedBy)
	if nfkc != certifiedBy {
		if isReservedCertifiedBy(nfkc) {
			return validators.Unprocessable("metadata.yaml: 'certified_by' must not be \"IBM\"")
		}

		return validators.Unprocessable("metadata.yaml: 'certified_by' must not contain compatibility characters")
	}

	// Step 3: reject the reserved name "IBM" (and visually similar variants like "I.B.M." or "i b m").
	if isReservedCertifiedBy(certifiedBy) {
		return validators.Unprocessable("metadata.yaml: 'certified_by' must not be \"IBM\"")
	}

	// Step 4: reject values that exceed the character limit.
	if utf8.RuneCountInString(certifiedBy) > maxCertifiedByLen {
		return validators.Unprocessable("metadata.yaml: 'certified_by' must not exceed %d characters", maxCertifiedByLen)
	}

	// Step 5: reject leading, trailing or repeated spaces.
	if strings.TrimSpace(certifiedBy) != certifiedBy || strings.Contains(certifiedBy, "  ") {
		return validators.Unprocessable("metadata.yaml: 'certified_by' must not contain leading, trailing or repeated spaces")
	}

	return nil
}

// isAllowedCertifiedByRune reports whether r is permitted in certified_by.
func isAllowedCertifiedByRune(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}

	return strings.ContainsRune(" .,&'-_()", r)
}

// isReservedCertifiedBy reports whether s is "IBM" once case, spaces and punctuation are ignored.
func isReservedCertifiedBy(s string) bool {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}

	return strings.EqualFold(b.String(), "IBM")
}

// validateCommonFields checks the fields required for every bundle type.
func validateCommonFields(id, typ, version, name, description string) error {
	if id == "" {
		return validators.Unprocessable("metadata.yaml: 'id' is required")
	}
	if !idPattern.MatchString(id) {
		return validators.Unprocessable("metadata.yaml: 'id' %q is invalid (allowed: 1-64 letters, digits, '.', '_' or '-', starting with a letter or digit)", id)
	}
	if typ == "" {
		return validators.Unprocessable("metadata.yaml: 'type' is required")
	}
	if version == "" {
		return validators.Unprocessable("metadata.yaml: 'version' is required")
	}
	if !versionPattern.MatchString(version) {
		return validators.Unprocessable("metadata.yaml: 'version' %q is invalid (allowed: 1-64 letters, digits, '.', '_', '+' or '-', starting with a letter or digit)", version)
	}
	if strings.TrimSpace(name) == "" {
		return validators.Unprocessable("metadata.yaml: 'name' is required")
	}
	if strings.TrimSpace(description) == "" {
		return validators.Unprocessable("metadata.yaml: 'description' is required")
	}

	return nil
}
