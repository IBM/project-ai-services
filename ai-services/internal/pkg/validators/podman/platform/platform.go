package platform

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

const (
	defaultMinRHELMajor = 9
	defaultMinRHELMinor = 6

	rocmMinRHELMajor = 10
	rocmMinRHELMinor = 3
)

// PlatformRule validates that the operating system is RHEL at or above a minimum version.
type PlatformRule struct {
	name       string
	minMajor   int
	minMinor   int
	purpose    string // what the minimum version is required for, e.g. "ROCm"; empty for the default rule
	minVersion string
}

// NewPlatformRule returns the default rule: RHEL 9.6 or higher.
func NewPlatformRule() *PlatformRule {
	return newPlatformRule("rhel", defaultMinRHELMajor, defaultMinRHELMinor, "")
}

// NewROCmPlatformRule returns the rule for AMD GPU hosts: RHEL 10.3 or higher, the release the
// ROCm stack and the vLLM ROCm image are built for.
func NewROCmPlatformRule() *PlatformRule {
	return newPlatformRule("rhel-rocm", rocmMinRHELMajor, rocmMinRHELMinor, "ROCm")
}

func newPlatformRule(name string, minMajor, minMinor int, purpose string) *PlatformRule {
	return &PlatformRule{
		name:       name,
		minMajor:   minMajor,
		minMinor:   minMinor,
		purpose:    purpose,
		minVersion: fmt.Sprintf("%d.%d", minMajor, minMinor),
	}
}

func (r *PlatformRule) Name() string {
	return r.name
}

func (r *PlatformRule) Description() string {
	if r.purpose != "" {
		return fmt.Sprintf("Validates that the operating system is RHEL version %s or higher, as required for %s.", r.minVersion, r.purpose)
	}

	return fmt.Sprintf("Validates that the operating system is RHEL version %s or higher.", r.minVersion)
}

func (r *PlatformRule) Verify(_ context.Context) error {
	logger.Debugln("Validating operating system...")

	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return err
	}

	return r.checkRHELVersion(string(data))
}

// checkRHELVersion verifies that the os-release contents describe RHEL at or above the rule's minimum version.
func (r *PlatformRule) checkRHELVersion(osInfo string) error {
	// verify if OS is RHEL
	isRHEL := strings.Contains(osInfo, "Red Hat Enterprise Linux") ||
		strings.Contains(osInfo, `ID="rhel"`) ||
		strings.Contains(osInfo, `ID=rhel`)

	if !isRHEL {
		return fmt.Errorf("unsupported operating system: only RHEL is supported")
	}

	// fetch rhel version
	version, err := fetchRhelVersion(osInfo)
	if err != nil {
		return err
	}

	major, minor, err := parseMajorMinor(version)
	if err != nil {
		return err
	}

	if major < r.minMajor || (major == r.minMajor && minor < r.minMinor) {
		if r.purpose != "" {
			return fmt.Errorf("unsupported RHEL version: %s. Minimum required version for %s is %s", version, r.purpose, r.minVersion)
		}

		return fmt.Errorf("unsupported RHEL version: %s. Minimum required version is %s", version, r.minVersion)
	}

	return nil
}

// fetchRhelVersion -> fetches the Rhel version from /etc/os-release.
func fetchRhelVersion(osInfo string) (string, error) {
	idx := strings.Index(osInfo, "VERSION_ID=")
	if idx == -1 {
		return "", fmt.Errorf("unable to determine OS version")
	}

	rest := osInfo[idx+len("VERSION_ID="):]
	if end := strings.IndexByte(rest, '\n'); end != -1 {
		rest = rest[:end]
	}

	version := strings.Trim(rest, `"`)

	return version, nil
}

// parseMajorMinor parses a "<major>[.<minor>]" version string. A missing minor is treated as 0.
func parseMajorMinor(version string) (major, minor int, err error) {
	parts := strings.Split(version, ".")

	major, err = strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("unable to parse OS version %q: %w", version, err)
	}

	if len(parts) > 1 {
		minor, err = strconv.Atoi(parts[1])
		if err != nil {
			return 0, 0, fmt.Errorf("unable to parse OS version %q: %w", version, err)
		}
	}

	return major, minor, nil
}

func (r *PlatformRule) Message() string {
	if r.purpose != "" {
		return fmt.Sprintf("The LPAR is running a supported version of the operating system for %s (RHEL %s or higher).", r.purpose, r.minVersion)
	}

	return fmt.Sprintf("The LPAR is running a supported version of the operating system (RHEL %s or higher).", r.minVersion)
}

func (r *PlatformRule) Level() constants.ValidationLevel {
	return constants.ValidationLevelError
}

func (r *PlatformRule) Hint() string {
	if r.purpose != "" {
		return fmt.Sprintf("%s requires RHEL version %s or higher, please install or upgrade to a supported platform", r.purpose, r.minVersion)
	}

	return fmt.Sprintf("This tool requires RHEL version %s, please install or upgrade to a supported platform", r.minVersion)
}
