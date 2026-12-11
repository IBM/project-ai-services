package model

import (
	"testing"

	"github.com/stretchr/testify/assert"

	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

func templateTestEntries() []catalogTypes.ModelCatalogEntry {
	return []catalogTypes.ModelCatalogEntry{
		{
			ID: "z-model", Name: "Z", CertifiedBy: "IBM", Description: "zed",
			ComponentType: catalogTypes.ComponentType{ID: "llm"},
			Providers: []catalogTypes.ModelCatalogProvider{
				{ID: "vllm-spyre", DeploymentType: catalogConstants.DeploymentTypeLocal, DefaultModel: true},
				{ID: "vllm-cpu", DeploymentType: catalogConstants.DeploymentTypeLocal},
				{ID: "watsonx", DeploymentType: catalogConstants.DeploymentTypeRemote},
			},
		},
		{
			ID:            "a-model",
			ComponentType: catalogTypes.ComponentType{ID: "llm"},
			Providers:     []catalogTypes.ModelCatalogProvider{{ID: "watsonx", DeploymentType: catalogConstants.DeploymentTypeRemote}},
		},
		{
			ID:            "embed",
			ComponentType: catalogTypes.ComponentType{ID: "embedding"},
			Providers:     []catalogTypes.ModelCatalogProvider{{ID: "vllm-cpu", DeploymentType: catalogConstants.DeploymentTypeLocal}},
		},
	}
}

func TestFilterByProvider(t *testing.T) {
	t.Run("empty provider keeps everything", func(t *testing.T) {
		entries := templateTestEntries()
		assert.Equal(t, entries, filterByProvider(entries, ""))
	})

	t.Run("narrows providers and drops entries without it", func(t *testing.T) {
		entries := templateTestEntries()
		got := filterByProvider(entries, "vllm-cpu")

		assert.Len(t, got, 2)
		assert.Equal(t, "z-model", got[0].ID)
		assert.Equal(t, []catalogTypes.ModelCatalogProvider{{ID: "vllm-cpu", DeploymentType: catalogConstants.DeploymentTypeLocal}}, got[0].Providers)
		assert.Equal(t, "embed", got[1].ID)
		// the input is not modified
		assert.Len(t, entries[0].Providers, 3)
	})

	t.Run("unknown provider", func(t *testing.T) {
		assert.Empty(t, filterByProvider(templateTestEntries(), "nope"))
	})
}

func TestSortCatalogEntries(t *testing.T) {
	entries := templateTestEntries()
	sortCatalogEntries(entries)

	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}

	assert.Equal(t, []string{"embed", "a-model", "z-model"}, ids)
}

func templateTestDeployOptions() *catalogTypes.ModelDeployOptions {
	return &catalogTypes.ModelDeployOptions{
		ID: "z-model",
		Providers: []catalogTypes.ModelDeployProvider{
			{
				ID: "vllm-spyre", DeploymentType: catalogConstants.DeploymentTypeLocal,
				Profiles: []catalogTypes.ModelDeployProfile{{ID: "standard", Default: true}, {ID: "compact-4k"}},
			},
			{
				ID: "vllm-cpu", DeploymentType: catalogConstants.DeploymentTypeLocal,
				Profiles: []catalogTypes.ModelDeployProfile{{ID: "standard", Default: true}},
			},
			{ID: "watsonx", DeploymentType: catalogConstants.DeploymentTypeRemote},
		},
	}
}

func TestModelLines(t *testing.T) {
	entries := templateTestEntries()

	t.Run("default", func(t *testing.T) {
		assert.Equal(t, []string{
			"- z-model (Z)",
			"  Description: zed",
			"  Type: llm",
			"  Providers (Deployment-Type): vllm-spyre (local), vllm-cpu (local), watsonx (remote)",
		}, modelLines(entries[0], false))
	})

	t.Run("wide adds the certifying party", func(t *testing.T) {
		assert.Equal(t, []string{
			"- z-model (Z)",
			"  Description: zed",
			"  Type: llm",
			"  Certified By: IBM",
			"  Providers (Deployment-Type): vllm-spyre (local), vllm-cpu (local), watsonx (remote)",
		}, modelLines(entries[0], true))
	})

	t.Run("missing name, description and certifier", func(t *testing.T) {
		assert.Equal(t, []string{
			"- a-model",
			"  Type: llm",
			"  Certified By: -",
			"  Providers (Deployment-Type): watsonx (remote)",
		}, modelLines(entries[1], true))
	})
}

func TestProfileLines(t *testing.T) {
	entries := templateTestEntries()

	t.Run("one line per local provider under a heading, default marked", func(t *testing.T) {
		assert.Equal(t, []string{
			"  Supported Profiles:",
			"    vllm-spyre: standard (default), compact-4k",
			"    vllm-cpu: standard (default)",
		}, profileLines(entries[0].Providers, templateTestDeployOptions()))
	})

	t.Run("only the providers of the entry are listed", func(t *testing.T) {
		narrowed := filterByProvider(templateTestEntries(), "vllm-cpu")[0]

		assert.Equal(t, []string{
			"  Supported Profiles:",
			"    vllm-cpu: standard (default)",
		}, profileLines(narrowed.Providers, templateTestDeployOptions()))
	})

	t.Run("nothing without deploy options", func(t *testing.T) {
		assert.Empty(t, profileLines(entries[0].Providers, nil))
	})

	t.Run("nothing for remote providers", func(t *testing.T) {
		assert.Empty(t, profileLines(entries[1].Providers, templateTestDeployOptions()))
	})
}

func TestProvidersString_NoProviders(t *testing.T) {
	assert.Equal(t, "-", providersString(nil))
}

func TestNewTemplatesCmd(t *testing.T) {
	cmd := newTemplatesCmd()

	for name, short := range map[string]string{"type": "t", "provider": "p", "output": "o", "runtime": "r", "show-profiles": ""} {
		f := cmd.Flags().Lookup(name)
		if assert.NotNil(t, f, name) {
			assert.Equal(t, short, f.Shorthand)
		}
	}

	assert.Nil(t, cmd.Flags().Lookup("template"))
	assert.Error(t, cmd.Args(cmd, []string{"extra"}))
}

func TestTemplatesCmd_RuntimeAlwaysRequired(t *testing.T) {
	t.Run("missing runtime is rejected", func(t *testing.T) {
		cmd := newTemplatesCmd()

		assert.ErrorContains(t, cmd.PreRunE(cmd, nil), `required flag(s) "runtime" not set`)
	})

	t.Run("missing runtime is rejected with --show-profiles too", func(t *testing.T) {
		cmd := newTemplatesCmd()
		assert.NoError(t, cmd.Flags().Set("show-profiles", "true"))

		assert.ErrorContains(t, cmd.PreRunE(cmd, nil), `required flag(s) "runtime" not set`)
	})

	t.Run("invalid runtime is rejected", func(t *testing.T) {
		cmd := newTemplatesCmd()
		assert.NoError(t, cmd.Flags().Set("runtime", "docker"))

		assert.ErrorContains(t, cmd.PreRunE(cmd, nil), "invalid runtime type")
	})

	t.Run("valid runtime is accepted", func(t *testing.T) {
		cmd := newTemplatesCmd()
		assert.NoError(t, cmd.Flags().Set("runtime", "podman"))

		assert.NoError(t, cmd.PreRunE(cmd, nil))
	})
}

func TestNarrowToRuntime(t *testing.T) {
	entry := templateTestEntries()[0]
	// vllm-cpu does not support the runtime: it is missing from the deploy options.
	options := &catalogTypes.ModelDeployOptions{
		Providers: []catalogTypes.ModelDeployProvider{
			{ID: "vllm-spyre", DeploymentType: catalogConstants.DeploymentTypeLocal},
			{ID: "watsonx", DeploymentType: catalogConstants.DeploymentTypeRemote},
		},
	}

	t.Run("drops the local providers missing from the deploy options and keeps remote ones", func(t *testing.T) {
		got := narrowToRuntime(entry, options)

		assert.Equal(t, []catalogTypes.ModelCatalogProvider{
			{ID: "vllm-spyre", DeploymentType: catalogConstants.DeploymentTypeLocal, DefaultModel: true},
			{ID: "watsonx", DeploymentType: catalogConstants.DeploymentTypeRemote},
		}, got.Providers)
		// the input is not modified
		assert.Len(t, entry.Providers, 3)
	})

	t.Run("without deploy options the entry is unchanged", func(t *testing.T) {
		assert.Equal(t, entry, narrowToRuntime(entry, nil))
	})
}
