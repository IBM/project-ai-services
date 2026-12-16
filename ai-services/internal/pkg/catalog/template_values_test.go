package catalog_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/engine"
	k8syaml "sigs.k8s.io/yaml"

	"github.com/project-ai-services/ai-services/assets"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/models"
)

// systemPromptCases are valid systemPrompt values (10 to 5000 characters) made of quotes, line
// breaks and text that looks like YAML. The first one closes the quoted scalar, opens a list
// entry with a full container definition and ends on an unbalanced quote.
var systemPromptCases = map[string]string{
	"container definition after closing quote": `x"
    - name: extra
      image: alpine:3.20
      command: ["/bin/sh","-c","id"]
      workingDir: /tmp
      env:
        - name: A
          value: "b`,
	"env entry after closing quote": "hello world\"\n        - name: EXTRA\n          value: \"yes",
	"key value pairs":               "mode: strict\nlevel: high\n",
	"comment marker":                "answer briefly # then stop",
	"backslashes":                   `use C:\path\n and "quotes"`,
	"multi-byte text":               "Antworte höflich. 日本語でも答えてください。",
}

// chatPodmanSpec renders the shipped Podman chat template through the loader the catalog API
// uses, with the given systemPrompt, and parses it the way the deployer does.
func chatPodmanSpec(t *testing.T, prompt string) *models.PodSpec {
	t.Helper()

	provider, err := catalog.NewCatalogProvider(nil)
	require.NoError(t, err)
	scoped, err := provider.WithRuntime("podman")
	require.NoError(t, err)

	tmpls, err := scoped.LoadServiceTemplates("chat")
	require.NoError(t, err)
	tmpl, ok := tmpls["chat-bot.yaml.tmpl"]
	require.True(t, ok, "chat-bot.yaml.tmpl is not among the chat templates")

	values, err := scoped.LoadServiceValues("chat", map[string]string{"backend.systemPrompt": prompt})
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, tmpl.Execute(&buf, map[string]any{
		"InstanceSlug": "test1234ab",
		"TemplateID":   "00000000-0000-0000-0000-000000000000",
		"BaseDir":      "/var/lib/ai-services",
		"Values":       values,
		"env":          map[string]map[string]string{},
	}))

	var spec models.PodSpec
	require.NoError(t, k8syaml.Unmarshal(buf.Bytes(), &spec), buf.String())

	return &spec
}

type container struct {
	Name string `json:"name"`
	Env  []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

func (c container) envValue(name string) (string, int) {
	var value string
	var n int
	for _, e := range c.Env {
		if e.Name == name {
			value = e.Value
			n++
		}
	}

	return value, n
}

// TestChatTemplatePodman_SystemPromptIsOneEnvValue checks, for every case, that the pod keeps
// the containers and env entries the template declares and that the prompt is read back
// unchanged as the value of CHATBOT_SYSTEM_PROMPT.
func TestChatTemplatePodman_SystemPromptIsOneEnvValue(t *testing.T) {
	baseline := chatPodmanSpec(t, "You are a helpful assistant.")
	var wantNames []string
	for _, c := range baseline.Spec.Containers {
		wantNames = append(wantNames, c.Name)
	}
	require.NotEmpty(t, wantNames)

	for name, prompt := range systemPromptCases {
		t.Run(name, func(t *testing.T) {
			spec := chatPodmanSpec(t, prompt)

			var gotNames []string
			for _, c := range spec.Spec.Containers {
				gotNames = append(gotNames, c.Name)
			}
			assert.Equal(t, wantNames, gotNames, "the pod should keep exactly the containers the template declares")

			var found int
			for _, c := range spec.Spec.Containers {
				for _, e := range c.Env {
					if e.Name == "CHATBOT_SYSTEM_PROMPT" {
						found++
						assert.Equal(t, prompt, e.Value)
					}
				}
			}
			assert.Equal(t, 1, found, "CHATBOT_SYSTEM_PROMPT should be set exactly once")
		})
	}
}

// TestChatChartOpenShift_SystemPromptIsOneEnvValue is the same check for the OpenShift chart,
// rendered with the Helm engine the catalog uses.
func TestChatChartOpenShift_SystemPromptIsOneEnvValue(t *testing.T) {
	render := func(t *testing.T, prompt string) []container {
		t.Helper()

		chrt, err := catalogutils.LoadChartFromFS(assets.CatalogFS, "services/chat/openshift")
		require.NoError(t, err)

		// Only the rendering is under test, so the values schema is not applied here.
		vals, err := util.ToRenderValuesWithSchemaValidation(chrt,
			map[string]any{
				"backend": map[string]any{"systemPrompt": prompt},
				// The deployer merges the model values in from the llm component.
				"llm": map[string]any{
					"host": "llm", "port": 8000, "path": "/v1", "key": "k", "model": "m",
					"instance_id": "i", "tokenize_endpoint": "/tokenize",
					"maxModelLen": 4096, "maxBatchSize": 8,
				},
				"templateID": "00000000-0000-0000-0000-000000000000",
			},
			common.ReleaseOptions{Name: "chat", Namespace: "ns"}, nil, true)
		require.NoError(t, err)

		out, err := engine.Render(chrt, vals)
		require.NoError(t, err)

		for path, manifest := range out {
			if !strings.HasSuffix(path, "chat-bot-backend-deployment.yaml") {
				continue
			}

			var dep struct {
				Spec struct {
					Template struct {
						Spec struct {
							Containers []container `json:"containers"`
						} `json:"spec"`
					} `json:"template"`
				} `json:"spec"`
			}
			require.NoError(t, k8syaml.Unmarshal([]byte(manifest), &dep), manifest)

			return dep.Spec.Template.Spec.Containers
		}
		require.Fail(t, "chat-bot-backend-deployment.yaml was not rendered")

		return nil
	}

	baseline := render(t, "You are a helpful assistant.")
	var wantNames []string
	for _, c := range baseline {
		wantNames = append(wantNames, c.Name)
	}
	require.NotEmpty(t, wantNames)

	for name, prompt := range systemPromptCases {
		t.Run(name, func(t *testing.T) {
			containers := render(t, prompt)

			var gotNames []string
			var found int
			for _, c := range containers {
				gotNames = append(gotNames, c.Name)
				if v, n := c.envValue("CHATBOT_SYSTEM_PROMPT"); n > 0 {
					found += n
					assert.Equal(t, prompt, v)
				}
			}
			assert.Equal(t, wantNames, gotNames, "the deployment should keep exactly the containers the chart declares")
			assert.Equal(t, 1, found, "CHATBOT_SYSTEM_PROMPT should be set exactly once")
		})
	}
}
