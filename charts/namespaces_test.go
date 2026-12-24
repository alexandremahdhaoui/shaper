//go:build unit

// Copyright 2026 Alexandre Mahdhaoui
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package charts_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

type namespaces struct {
	Assignment string `json:"assignmentNamespace"`
	Profile    string `json:"profileNamespace"`
}

type apiValues struct {
	Config namespaces `json:"config"`
}

func readYAML(t *testing.T, path string, into any) {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(content, into))
}

func TestAnInstallationWithoutOwnNamespacesKeepsItsMatches(t *testing.T) {
	var api apiValues
	var webhooks namespaces
	readYAML(t, "shaper-api/values.yaml", &api)
	readYAML(t, "shaper-webhooks/values.yaml", &webhooks)

	searchesAssignmentsEverywhereAndProfilesInDefault := namespaces{Assignment: "", Profile: "default"}
	assert.Equal(t, searchesAssignmentsEverywhereAndProfilesInDefault, api.Config)
	assert.Equal(t, searchesAssignmentsEverywhereAndProfilesInDefault, webhooks)
}

func TestTheTestEnvironmentGivesBothChartsTheSameNamespaces(t *testing.T) {
	var forge struct {
		Engines []struct {
			Testenv []struct {
				Spec struct {
					Charts []struct {
						Name   string         `json:"name"`
						Values map[string]any `json:"values"`
					} `json:"charts"`
				} `json:"spec"`
			} `json:"testenv"`
		} `json:"engines"`
	}
	readYAML(t, "../forge.yaml", &forge)

	installed := map[string]map[string]any{}
	for _, engine := range forge.Engines {
		for _, step := range engine.Testenv {
			for _, chart := range step.Spec.Charts {
				installed[chart.Name] = chart.Values
			}
		}
	}

	api, isMap := installed["shaper-api"]["config"].(map[string]any)
	require.True(t, isMap)
	for _, key := range []string{"assignmentNamespace", "profileNamespace"} {
		assert.Equal(t, "shaper-system", api[key], key)
		assert.Equal(t, api[key], installed["shaper-webhooks"][key], key)
	}
}
