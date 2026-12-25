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

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	runMainVariable = "SHAPER_CONTROLLER_TEST_RUNS_MAIN"
	shaperAPI       = "/apis/shaper.amahdha.com/v1alpha1"
)

func TestMain(m *testing.M) {
	if os.Getenv(runMainVariable) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestTheStartedControllerAsksKubernetesOnlyForItsNamespace(t *testing.T) {
	for namespace, expected := range map[string][]string{
		"machines": {shaperAPI + "/namespaces/machines/assignments", shaperAPI + "/namespaces/machines/profiles"},
		"":         {shaperAPI + "/assignments", shaperAPI + "/profiles"},
	} {
		t.Run("namespace "+namespace, func(t *testing.T) {
			assert.ElementsMatch(t, expected, firstPathOfEachResource(t, namespace))
		})
	}
}

func firstPathOfEachResource(t *testing.T, namespace string) []string {
	t.Helper()
	asked := make(chan string, 100)
	kubernetes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resource := filepath.Base(r.URL.Path)
		switch {
		case r.URL.Path == "/api":
			_, _ = fmt.Fprint(w, `{"kind":"APIVersions","versions":["v1"]}`)
		case r.URL.Path == "/apis":
			_, _ = fmt.Fprint(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"shaper.amahdha.com",
				"versions":[{"groupVersion":"shaper.amahdha.com/v1alpha1","version":"v1alpha1"}],
				"preferredVersion":{"groupVersion":"shaper.amahdha.com/v1alpha1","version":"v1alpha1"}}]}`)
		case r.URL.Path == shaperAPI:
			_, _ = fmt.Fprint(w, `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"shaper.amahdha.com/v1alpha1","resources":[
				{"name":"assignments","singularName":"assignment","namespaced":true,"kind":"Assignment","verbs":["list","watch"]},
				{"name":"profiles","singularName":"profile","namespaced":true,"kind":"Profile","verbs":["list","watch"]}]}`)
		case resource != "assignments" && resource != "profiles":
			http.NotFound(w, r)
		default:
			asked <- r.URL.Path
			if r.URL.Query().Get("watch") != "" {
				<-r.Context().Done()
				return
			}
			kind := map[string]string{"assignments": "AssignmentList", "profiles": "ProfileList"}[resource]
			_, _ = fmt.Fprintf(w, `{"kind":%q,"apiVersion":"shaper.amahdha.com/v1alpha1","metadata":{"resourceVersion":"1"},"items":[]}`, kind)
		}
	}))
	t.Cleanup(kubernetes.Close)

	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(kubeconfig, fmt.Appendf(nil, `{"apiVersion":"v1","kind":"Config","current-context":"test",
		"clusters":[{"name":"test","cluster":{"server":%q}}],
		"contexts":[{"name":"test","context":{"cluster":"test","user":"test"}}],
		"users":[{"name":"test","user":{}}]}`, kubernetes.URL), 0o600))

	var printed strings.Builder
	controller := exec.Command(os.Args[0])
	controller.Stdout, controller.Stderr = &printed, &printed
	controller.Env = append(os.Environ(),
		runMainVariable+"=1",
		"KUBECONFIG="+kubeconfig,
		"SHAPER_CONTROLLER_NAMESPACE="+namespace,
		"SHAPER_CONTROLLER_METRICS_ADDR=0",
		"SHAPER_CONTROLLER_HEALTH_ADDR=127.0.0.1:0",
	)
	require.NoError(t, controller.Start())
	t.Cleanup(func() {
		_ = controller.Process.Kill()
		_ = controller.Wait()
		if t.Failed() {
			t.Log(printed.String())
		}
	})

	paths := map[string]string{}
	deadline := time.After(60 * time.Second)
	for len(paths) < 2 {
		select {
		case path := <-asked:
			if resource := filepath.Base(path); paths[resource] == "" {
				paths[resource] = path
			}
		case <-deadline:
			t.Fatal("the controller did not ask for both resources")
		}
	}
	return []string{paths["assignments"], paths["profiles"]}
}
