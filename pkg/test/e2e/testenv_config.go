//go:build e2e

// Copyright 2024 Alexandre Mahdhaoui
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

package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var ErrEnvVarNotSet = errors.New("testenv environment variable not set")

var ErrStateFileNotFound = errors.New("testenv-vm state file not found")

var ErrVMIPNotFound = errors.New("VM IP address not found")

type TestenvConfig struct {
	VMPXEClientIP  string
	VMPXEClientMAC string

	SSHKeyPath string

	BridgeIP        string
	BridgeInterface string

	Kubeconfig string

	ProjectRoot string

	VMNamePrefix    string
	DnsmasqServerIP string
}

type testenvVMState struct {
	ID        string `json:"id"`
	Stage     string `json:"stage"`
	Status    string `json:"status"`
	Resources struct {
		Keys map[string]struct {
			State struct {
				PrivateKeyPath string `json:"privateKeyPath"`
			} `json:"state"`
		} `json:"keys"`
		Networks map[string]struct {
			State struct {
				IP            string `json:"ip"`
				InterfaceName string `json:"interfaceName"`
			} `json:"state"`
		} `json:"networks"`
		VMs map[string]struct {
			State struct {
				Name string `json:"name"`
				MAC  string `json:"mac"`
				UUID string `json:"uuid"`
			} `json:"state"`
		} `json:"vms"`
	} `json:"resources"`
}

func LoadTestenvConfig() (*TestenvConfig, error) {
	cfg, envErr := loadFromEnv()
	if envErr == nil {
		return cfg, nil
	}

	cfg, stateErr := loadFromStateFile()
	if stateErr == nil {
		return cfg, nil
	}

	return nil, errors.Join(envErr, stateErr)
}

func loadFromEnv() (*TestenvConfig, error) {
	cfg := &TestenvConfig{}
	var missing []string

	cfg.VMPXEClientIP = os.Getenv("TESTENV_VM_PXECLIENT_IP")
	cfg.VMPXEClientMAC = os.Getenv("TESTENV_VM_PXECLIENT_MAC")
	cfg.SSHKeyPath = os.Getenv("TESTENV_KEY_VMSSH_PRIVATE_PATH")
	cfg.BridgeIP = os.Getenv("TESTENV_NETWORK_TESTNETWORK_IP")
	cfg.BridgeInterface = os.Getenv("TESTENV_NETWORK_TESTNETWORK_INTERFACE")
	cfg.VMNamePrefix = os.Getenv("TESTENV_VM_NAME_PREFIX")
	cfg.DnsmasqServerIP = os.Getenv("TESTENV_VM_DNSMASQSERVER_IP")

	cfg.Kubeconfig = os.Getenv("KUBECONFIG")
	if cfg.Kubeconfig == "" {
		missing = append(missing, "KUBECONFIG")
	}

	if len(missing) > 0 {
		return cfg, errors.Join(ErrEnvVarNotSet,
			errors.New("missing: "+strings.Join(missing, ", ")))
	}

	cfg.ProjectRoot = findProjectRoot()

	return cfg, nil
}

func loadFromStateFile() (*TestenvConfig, error) {
	stateDir := os.Getenv("TESTENV_VM_STATE_DIR")
	if stateDir == "" {
		stateDir = filepath.Join(findProjectRoot(), ".forge", "testenv-vm", "state")
	}

	stateFilesDir := filepath.Join(stateDir, "state")
	entries, err := os.ReadDir(stateFilesDir)
	if err != nil {
		return nil, errors.Join(ErrStateFileNotFound, err)
	}

	var stateFile string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "testenv-") && strings.HasSuffix(entry.Name(), ".json") {
			candidatePath := filepath.Join(stateFilesDir, entry.Name())
			data, err := os.ReadFile(candidatePath)
			if err != nil {
				continue
			}
			var state testenvVMState
			if err := json.Unmarshal(data, &state); err != nil {
				continue
			}
			if state.Stage == "e2e" && state.Status == "ready" {
				stateFile = candidatePath
				break
			}
		}
	}

	if stateFile == "" {
		return nil, errors.Join(ErrStateFileNotFound, errors.New("no e2e state file found in "+stateFilesDir))
	}

	data, err := os.ReadFile(stateFile)
	if err != nil {
		return nil, errors.Join(ErrStateFileNotFound, err)
	}

	var state testenvVMState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, errors.Join(ErrStateFileNotFound, err)
	}

	cfg := &TestenvConfig{}

	if keyState, ok := state.Resources.Keys["VmSsh"]; ok {
		cfg.SSHKeyPath = keyState.State.PrivateKeyPath
	}

	if netState, ok := state.Resources.Networks["TestNetwork"]; ok {
		cfg.BridgeIP = netState.State.IP
		cfg.BridgeInterface = netState.State.InterfaceName
	}

	if vmState, ok := state.Resources.VMs["PxeClient"]; ok {
		cfg.VMPXEClientMAC = vmState.State.MAC

		vmIP, _ := getVMIPFromLibvirt(vmState.State.Name)
		cfg.VMPXEClientIP = vmIP
	}

	cfg.VMNamePrefix = os.Getenv("TESTENV_VM_NAME_PREFIX")
	cfg.DnsmasqServerIP = os.Getenv("TESTENV_VM_DNSMASQSERVER_IP")

	cfg.Kubeconfig = os.Getenv("KUBECONFIG")
	if cfg.Kubeconfig == "" {
		homeDir, _ := os.UserHomeDir()
		kubeconfigPaths := []string{
			filepath.Join(stateDir, "kubeconfig"),
			filepath.Join(homeDir, ".kube", "config"),
		}
		for _, path := range kubeconfigPaths {
			if _, err := os.Stat(path); err == nil {
				cfg.Kubeconfig = path
				break
			}
		}
	}

	var missing []string
	if cfg.Kubeconfig == "" {
		missing = append(missing, "Kubeconfig")
	}

	if len(missing) > 0 {
		return cfg, errors.New("missing fields from state file: " + strings.Join(missing, ", "))
	}

	cfg.ProjectRoot = findProjectRoot()

	return cfg, nil
}

func findProjectRoot() string {
	if root := os.Getenv("PROJECT_ROOT"); root != "" {
		return root
	}

	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}

	dir := cwd
	for {
		goModPath := filepath.Join(dir, "go.mod")
		if _, err := os.Stat(goModPath); err == nil {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	stateDir := os.Getenv("TESTENV_VM_STATE_DIR")
	if stateDir != "" {
		dir := stateDir
		for i := 0; i < 10; i++ {
			goModPath := filepath.Join(dir, "go.mod")
			if _, err := os.Stat(goModPath); err == nil {
				return dir
			}
			dir = filepath.Dir(dir)
		}
	}

	return ""
}

func getVMIPFromLibvirt(vmName string) (string, error) {
	cmd := exec.Command("virsh", "domifaddr", vmName)
	output, err := cmd.Output()
	if err != nil {
		return "", errors.Join(errors.New("virsh domifaddr failed"), err)
	}

	lines := strings.Split(string(output), "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[2] == "ipv4" {
			ipWithMask := fields[3]
			ip := strings.Split(ipWithMask, "/")[0]
			return ip, nil
		}
	}

	return "", errors.New("no IPv4 address found in virsh output")
}

func MustLoadTestenvConfig() *TestenvConfig {
	cfg, err := LoadTestenvConfig()
	if err != nil {
		panic("failed to load testenv config: " + err.Error())
	}
	return cfg
}
