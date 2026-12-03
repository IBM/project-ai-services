package models

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/profiles"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

func TestList(t *testing.T) {
	fsys := fstest.MapFS{
		"llm/p/models.yaml": &fstest.MapFile{Data: []byte(`
- id: org/model-a
  default: false
  description: |-
    line one

    line two
- id: org/model-b
  default: true
  description: desc b
`)},
		"llm/bad/models.yaml": &fstest.MapFile{Data: []byte("not: [a list")},
	}

	t.Run("parses entries", func(t *testing.T) {
		got, err := List(fsys, "llm/p")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 models, got %d", len(got))
		}
		if got[0].ID != "org/model-a" || got[0].Description != "line one\n\nline two" {
			t.Errorf("unexpected first model: %+v", got[0])
		}
		if !got[1].Default {
			t.Errorf("expected second model to be default")
		}
	})

	t.Run("missing file is not an error", func(t *testing.T) {
		got, err := List(fsys, "llm/none")
		if err != nil || got != nil {
			t.Fatalf("expected nil, nil; got %v, %v", got, err)
		}
	})

	t.Run("invalid yaml returns error", func(t *testing.T) {
		if _, err := List(fsys, "llm/bad"); err == nil {
			t.Fatal("expected parse error")
		}
	})
}

func TestFind(t *testing.T) {
	fsys := fstest.MapFS{
		"llm/p/models.yaml":   &fstest.MapFile{Data: []byte("- id: a\n- id: b\n  name: B\n")},
		"llm/bad/models.yaml": &fstest.MapFile{Data: []byte("not: [a list")},
	}

	t.Run("found", func(t *testing.T) {
		m, err := Find(fsys, "llm/p", "b")
		if err != nil || m == nil || m.Name != "B" {
			t.Fatalf("got %+v, %v", m, err)
		}
	})

	t.Run("not listed", func(t *testing.T) {
		if m, err := Find(fsys, "llm/p", "zzz"); err != nil || m != nil {
			t.Fatalf("expected nil, nil; got %+v, %v", m, err)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		if m, err := Find(fsys, "llm/none", "a"); err != nil || m != nil {
			t.Fatalf("expected nil, nil; got %+v, %v", m, err)
		}
	})

	t.Run("invalid yaml returns error", func(t *testing.T) {
		if _, err := Find(fsys, "llm/bad", "a"); err == nil {
			t.Fatal("expected parse error")
		}
	})
}

func TestSetInfo(t *testing.T) {
	t.Run("sets name and type id when empty", func(t *testing.T) {
		r := &types.ModelDeployOptions{}
		SetInfo(r, "Granite", "llm")
		if r.Name != "Granite" || r.ComponentType.ID != "llm" {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("first provider wins", func(t *testing.T) {
		r := &types.ModelDeployOptions{}
		SetInfo(r, "Granite", "llm")
		SetInfo(r, "Other", "embedding")
		if r.Name != "Granite" || r.ComponentType.ID != "llm" {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("fills only the missing field", func(t *testing.T) {
		r := &types.ModelDeployOptions{Name: "Preset"}
		SetInfo(r, "Granite", "llm")
		if r.Name != "Preset" || r.ComponentType.ID != "llm" {
			t.Errorf("got %+v", r)
		}
	})
}

func TestSetComponentTypeNames(t *testing.T) {
	components := []types.Component{
		{ComponentType: types.ComponentType{ID: "embedding", Name: "Embedding", ShortName: "EMB"}},
		{ComponentType: types.ComponentType{ID: "llm", Name: "Large language model", ShortName: "LLM"}},
		{ComponentType: types.ComponentType{ID: "llm", Name: "Second", ShortName: "2nd"}},
	}

	t.Run("fills names from first component of matching type", func(t *testing.T) {
		ct := &types.ComponentType{ID: "llm"}
		SetComponentTypeNames(ct, components)
		if ct.Name != "Large language model" || ct.ShortName != "LLM" {
			t.Errorf("got %+v", ct)
		}
	})

	t.Run("keeps existing names", func(t *testing.T) {
		ct := &types.ComponentType{ID: "llm", Name: "Keep", ShortName: "K"}
		SetComponentTypeNames(ct, components)
		if ct.Name != "Keep" || ct.ShortName != "K" {
			t.Errorf("got %+v", ct)
		}
	})

	t.Run("no matching component leaves names empty", func(t *testing.T) {
		ct := &types.ComponentType{ID: "reranker"}
		SetComponentTypeNames(ct, components)
		if ct.Name != "" || ct.ShortName != "" {
			t.Errorf("got %+v", ct)
		}
	})
}

func TestBuildDeployProfiles(t *testing.T) {
	byID := map[string]profiles.Profile{
		"p1": {ID: "p1", Name: "P1", Description: "d1", Default: true, Params: map[string]any{
			"resources": map[string]any{"memory": 100, "accelerators": map[string]any{"ibm.com/spyre_pf": 4}},
		}},
		"p2": {ID: "p2", Name: "P2", Params: map[string]any{"resources": map[string]any{"memory": 200}}},
	}

	t.Run("maps profiles in model order with cpu and storage", func(t *testing.T) {
		got, err := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"p2", "p1"}}, byID, "prov", types.Resources{CPU: 2, Storage: 10})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 || got[0].ID != "p2" || got[1].ID != "p1" {
			t.Fatalf("unexpected order: %+v", got)
		}
		want := types.Resources{CPU: 2, Memory: 100, Storage: 10, Accelerators: map[string]int{"ibm.com/spyre_pf": 4}}
		if !reflect.DeepEqual(got[1].Resources, want) {
			t.Errorf("resources = %+v, want %+v", got[1].Resources, want)
		}
		if got[1].Name != "P1" || got[1].Description != "d1" {
			t.Errorf("unexpected metadata: %+v", got[1])
		}
	})

	t.Run("profile default flag used when model has no default_profile", func(t *testing.T) {
		got, _ := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"p1", "p2"}}, byID, "prov", types.Resources{})
		if !got[0].Default || got[1].Default {
			t.Errorf("defaults = %v, %v; want true, false", got[0].Default, got[1].Default)
		}
	})

	t.Run("model default_profile overrides profile flag", func(t *testing.T) {
		got, _ := BuildDeployProfiles(&types.Model{ID: "m", DefaultProfile: "p2", Profiles: []string{"p1", "p2"}}, byID, "prov", types.Resources{})
		if got[0].Default || !got[1].Default {
			t.Errorf("defaults = %v, %v; want false, true", got[0].Default, got[1].Default)
		}
	})

	t.Run("unknown profile id is an error", func(t *testing.T) {
		if _, err := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"nope"}}, byID, "prov", types.Resources{}); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("no profiles gives empty non-nil slice", func(t *testing.T) {
		got, err := BuildDeployProfiles(&types.Model{ID: "m"}, byID, "prov", types.Resources{})
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("got %v, %v", got, err)
		}
	})

	t.Run("invalid memory type returns error", func(t *testing.T) {
		invalidMemByID := map[string]profiles.Profile{
			"bad-mem": {ID: "bad-mem", Params: map[string]any{
				"resources": map[string]any{"memory": "200Gi"},
			}},
		}
		_, err := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"bad-mem"}}, invalidMemByID, "prov", types.Resources{})
		if err == nil {
			t.Fatal("expected error for non-int memory")
		}
	})

	t.Run("invalid resources type returns error", func(t *testing.T) {
		invalidResByID := map[string]profiles.Profile{
			"bad-res": {ID: "bad-res", Params: map[string]any{
				"resources": "not-a-map",
			}},
		}
		_, err := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"bad-res"}}, invalidResByID, "prov", types.Resources{})
		if err == nil {
			t.Fatal("expected error for non-map resources")
		}
	})

	t.Run("invalid accelerator count type returns error", func(t *testing.T) {
		invalidAccByID := map[string]profiles.Profile{
			"bad-acc": {ID: "bad-acc", Params: map[string]any{
				"resources": map[string]any{
					"accelerators": map[string]any{"ibm.com/spyre_pf": "four"},
				},
			}},
		}
		_, err := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"bad-acc"}}, invalidAccByID, "prov", types.Resources{})
		if err == nil {
			t.Fatal("expected error for non-int accelerator count")
		}
	})

	t.Run("invalid accelerator map type returns error", func(t *testing.T) {
		invalidAccByID := map[string]profiles.Profile{
			"bad-acc": {ID: "bad-acc", Params: map[string]any{
				"resources": map[string]any{
					"accelerators": "not-a-map",
				},
			}},
		}
		_, err := BuildDeployProfiles(&types.Model{ID: "m", Profiles: []string{"bad-acc"}}, invalidAccByID, "prov", types.Resources{})
		if err == nil {
			t.Fatal("expected error for non-map accelerators")
		}
	})
}

func TestFilterAndSortProviders(t *testing.T) {
	local, remote := constants.DeploymentTypeLocal, constants.DeploymentTypeRemote
	providers := []types.ModelDeployProvider{
		{ID: "watsonx", DeploymentType: remote},
		{ID: "vllm-spyre", DeploymentType: local},
		{ID: "vllm-cpu", DeploymentType: local, Default: true},
		{ID: "a-remote", DeploymentType: remote},
		{ID: "b-local", DeploymentType: local},
	}

	ids := func(ps []types.ModelDeployProvider) []string {
		out := make([]string, 0, len(ps))
		for _, p := range ps {
			out = append(out, p.ID)
		}

		return out
	}

	t.Run("local first, default first, then by id", func(t *testing.T) {
		got := ids(FilterAndSortProviders(providers, ""))
		want := []string{"vllm-cpu", "b-local", "vllm-spyre", "a-remote", "watsonx"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("filters by provider id", func(t *testing.T) {
		got := ids(FilterAndSortProviders(providers, "watsonx"))
		if !reflect.DeepEqual(got, []string{"watsonx"}) {
			t.Errorf("got %v", got)
		}
	})

	t.Run("unknown provider gives empty non-nil slice", func(t *testing.T) {
		got := FilterAndSortProviders(providers, "nope")
		if got == nil || len(got) != 0 {
			t.Errorf("got %v", got)
		}
	})

	t.Run("does not mutate input order", func(t *testing.T) {
		if providers[0].ID != "watsonx" {
			t.Errorf("input was reordered: %v", ids(providers))
		}
	})
}
