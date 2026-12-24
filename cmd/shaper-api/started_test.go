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
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runMainVariable = "SHAPER_API_TEST_RUNS_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainVariable) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestTheStartedProgramLogsWhichNamespaceItSearches(t *testing.T) {
	for configured, logged := range map[string]string{"machines": "machines", "": "all namespaces"} {
		t.Run("assignmentNamespace "+configured, func(t *testing.T) {
			config := filepath.Join(t.TempDir(), "config.json")
			require.NoError(t, os.WriteFile(config, fmt.Appendf(nil,
				`{"assignmentNamespace":%q,"profileNamespace":"templates","kubeconfigPath":"/missing"}`, configured), 0o600))
			program := exec.Command(os.Args[0])
			program.Env = append(os.Environ(), runMainVariable+"=1", ConfigPathEnvKey+"="+config)

			printed, err := program.CombinedOutput()

			require.Error(t, err)
			assert.Contains(t, string(printed), fmt.Sprintf(`"assignments":%q,"profiles":"templates"`, logged))
		})
	}
}
