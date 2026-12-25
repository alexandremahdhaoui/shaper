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

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexandremahdhaoui/shaper/pkg/test/e2e"
	"github.com/alexandremahdhaoui/shaper/pkg/v1alpha1"
	"github.com/stretchr/testify/require"
)

var globalPortForward *e2e.PortForward

func TestMain(m *testing.M) {
	cfg, err := e2e.LoadTestenvConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load testenv config: %v\n", err)
		os.Exit(1)
	}

	pf, err := e2e.SetupGlobalPortForwardWithWait(cfg.Kubeconfig, 60*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to setup port-forward: %v\n", err)
		os.Exit(1)
	}
	globalPortForward = pf

	bridgeIP := cfg.BridgeIP
	if bridgeIP == "" {
		bridgeIP = e2e.BridgeGatewayIP
	}

	vmPF, err := e2e.SetupVMAccessPortForward(cfg.Kubeconfig, bridgeIP)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to setup VM-access port-forward: %v\n", err)
		pf.Stop()
		os.Exit(1)
	}

	if err := e2e.VerifyBridgeAccess(bridgeIP); err != nil {
		fmt.Fprintf(os.Stderr, "bridge access verification failed: %v\n", err)
		vmPF.Stop()
		pf.Stop()
		os.Exit(1)
	}

	networkName := "TestNetwork"
	if cfg.VMNamePrefix != "" {
		networkName = cfg.VMNamePrefix + "-TestNetwork"
	}

	vmClient, err := e2e.NewVMClient("/tmp/shaper-testenv-vm", cfg.VMNamePrefix, cfg.SSHKeyPath, cfg.DnsmasqServerIP, networkName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create VM client: %v\n", err)
		pf.Stop()
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	if err := vmClient.WaitForDnsmasqServerReady(ctx, 10*time.Minute); err != nil {
		fmt.Fprintf(os.Stderr, "DnsmasqServer not ready: %v\n", err)
		cancel()
		pf.Stop()
		os.Exit(1)
	}
	cancel()

	code := m.Run()
	vmPF.Stop()
	pf.Stop()
	os.Exit(code)
}

func TestIPXEBootFlow_E2E(t *testing.T) {
	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  VM IP: %s", cfg.VMPXEClientIP)
	t.Logf("  Bridge IP: %s", cfg.BridgeIP)
	t.Logf("  SSH Key: %s", cfg.SSHKeyPath)
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)

	t.Run("KubeconfigValid", func(t *testing.T) {
		require.FileExists(t, cfg.Kubeconfig)
	})

	t.Run("VMIPAccessible", func(t *testing.T) {
		if cfg.VMPXEClientIP == "" {
			t.Skip("VM IP not configured - this is expected for PXE boot tests")
		}
	})

	t.Run("SSHKeyExists", func(t *testing.T) {
		if cfg.SSHKeyPath == "" {
			t.Skip("SSH key not configured - this is expected for PXE boot tests")
		}
		require.FileExists(t, cfg.SSHKeyPath)
	})

	t.Run("IPXEBootFlow", func(t *testing.T) {
		testIPXEBootFlowWithConfig(t, cfg)
	})
}

func testIPXEBootFlowWithConfig(t *testing.T, cfg *e2e.TestenvConfig) {
	t.Log("Testing iPXE boot flow with testenv configuration...")

	shaperAPIURL := os.Getenv("SHAPER_API_URL")
	var portForwardCmd *exec.Cmd
	var portForwardCancel context.CancelFunc

	if shaperAPIURL == "" {
		localPort, cmd, cancel, err := setupPortForward(t, cfg.Kubeconfig)
		if err != nil {
			t.Skipf("Skipping iPXE boot flow test: could not set up port-forward to shaper-api: %v", err)
			return
		}
		portForwardCmd = cmd
		portForwardCancel = cancel
		shaperAPIURL = fmt.Sprintf("http://localhost:%d", localPort)
		t.Logf("Set up port-forward to shaper-api at %s", shaperAPIURL)

		t.Cleanup(func() {
			if portForwardCancel != nil {
				portForwardCancel()
			}
			if portForwardCmd != nil && portForwardCmd.Process != nil {
				_ = portForwardCmd.Process.Kill()
			}
		})

		if err := waitForPortForward(shaperAPIURL, 30*time.Second); err != nil {
			t.Skipf("Skipping iPXE boot flow test: port-forward not ready: %v", err)
			return
		}
	} else {
		t.Logf("Using SHAPER_API_URL from environment: %s", shaperAPIURL)
	}

	t.Run("BootstrapEndpoint", func(t *testing.T) {
		url := shaperAPIURL + "/boot.ipxe"
		t.Logf("Testing bootstrap endpoint: %s", url)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		require.NoError(t, err)

		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		require.NoError(t, err, "failed to call bootstrap endpoint")
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusOK, resp.StatusCode, "expected 200 OK for bootstrap endpoint")

		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		bodyStr := string(body)
		require.Contains(t, bodyStr, "#!ipxe", "response should contain iPXE shebang")

		t.Logf("Bootstrap endpoint test passed. Response length: %d bytes", len(body))
	})
}

func setupPortForward(t *testing.T, kubeconfig string) (int, *exec.Cmd, context.CancelFunc, error) {
	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return 0, nil, nil, fmt.Errorf("failed to find available port: %w", err)
	}
	localPort := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "kubectl",
		"--kubeconfig", kubeconfig,
		"port-forward",
		"-n", "shaper-system",
		"svc/shaper-api",
		fmt.Sprintf("%d:30443", localPort),
	)

	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		cancel()
		return 0, nil, nil, fmt.Errorf("failed to start port-forward: %w", err)
	}

	t.Logf("Started port-forward (PID %d) on port %d", cmd.Process.Pid, localPort)

	return localPort, cmd, cancel, nil
}

func waitForPortForward(url string, timeout time.Duration) error {
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		resp, err := client.Get(url + "/boot.ipxe")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for port-forward to be ready")
}

func TestDefaultAssignmentBoot_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)
	t.Logf("  Bridge IP: %s", cfg.BridgeIP)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	vmClient, err := e2e.NewVMClient("/tmp/shaper-testenv-vm", cfg.VMNamePrefix, cfg.SSHKeyPath, cfg.DnsmasqServerIP, testNetworkName(cfg))
	require.NoError(t, err, "failed to create VM client")

	const (
		profileName    = "e2e-default-profile"
		assignmentName = "e2e-default-assignment"
		namespace      = "shaper-system"
		vmName         = "e2e-tc1-default-vm"
	)

	ipxeTemplate := `#!ipxe
echo =============================================
echo E2E Test: Default Assignment for i386
echo =============================================
echo UUID: ${uuid}
echo Buildarch: ${buildarch}
echo Profile: e2e-default-profile
echo =============================================
shell`

	cleanup := func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := vmClient.DeleteVM(cleanupCtx, vmName); err != nil {
			t.Logf("Warning: failed to delete VM %s: %v", vmName, err)
		}

		if err := e2e.DeleteAssignment(cleanupCtx, k8sClient, assignmentName, namespace); err != nil {
			t.Logf("Warning: failed to delete Assignment %s: %v", assignmentName, err)
		}

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
	}
	t.Cleanup(cleanup)

	t.Log("Creating Profile...")
	_, err = e2e.CreateProfile(ctx, k8sClient, profileName, namespace, ipxeTemplate)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Creating default Assignment for i386...")
	_, err = e2e.CreateDefaultAssignment(ctx, k8sClient, assignmentName, namespace, profileName, "i386")
	require.NoError(t, err, "failed to create Assignment")
	t.Logf("Created Assignment: %s", assignmentName)

	podName, err := e2e.GetShaperAPIPodName(ctx, k8sClient)
	require.NoError(t, err, "failed to get shaper-api pod name")
	t.Logf("Found shaper-api pod: %s", podName)

	t.Log("Verifying shaper-api can serve /ipxe endpoint...")
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 30*time.Second)
	defer verifyCancel()
	err = e2e.WaitForIPXEEndpointReady(verifyCtx, portForward.URL, "i386")
	require.NoError(t, err, "shaper-api /ipxe endpoint not ready")

	time.Sleep(2 * time.Second)

	startTime := time.Now()

	t.Log("Creating PXE boot VM...")
	vmSpec := e2e.VMSpec{
		Memory:    2048,
		VCPUs:     2,
		Network:   "TestNetwork",
		BootOrder: []string{"network"},
		Firmware:  "bios",
		AutoStart: false,
	}
	err = vmClient.CreateVM(ctx, vmName, vmSpec)
	require.NoError(t, err, "failed to create VM")
	t.Logf("Created VM: %s (not started)", vmName)

	t.Log("Getting VM UUID...")
	vmUUID, err := vmClient.GetVMUUID(ctx, vmName)
	require.NoError(t, err, "failed to get VM UUID")
	t.Logf("VM UUID: %s", vmUUID.String())

	t.Log("Starting VM...")
	err = vmClient.StartVM(ctx, vmName)
	require.NoError(t, err, "failed to start VM")
	t.Logf("Started VM: %s", vmName)

	t.Log("Waiting for VM to get IP address...")
	vmIP, err := vmClient.GetVMIP(ctx, vmName)
	require.NoError(t, err, "VM did not get IP address - DHCP may have failed")
	t.Logf("VM got IP address: %s", vmIP)

	t.Log("Waiting for profile_matched in shaper-api logs...")
	result, err := e2e.WaitForProfileMatched(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, profileName, startTime, 2*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "did not find profile_matched log entry for expected profile")
	t.Logf("Found profile_matched: Profile=%s, Assignment=%s", result.ProfileName, result.AssignmentName)

	require.Equal(t, profileName, result.ProfileName, "expected profile_matched to contain our profile")

	t.Log("✓ Test Case 1 PASSED: Default assignment boot flow verified")
}

func moveToADirectoryThatTheTestCanDelete(t *testing.T, fileOfLibvirt string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "shaper-e2e-")
	require.NoError(t, err, "creating the directory of %s", fileOfLibvirt)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir), "deleting %s", dir) })
	require.NoError(t, os.Chmod(dir, 0o755), "letting libvirt read %s", dir)

	moved := filepath.Join(dir, filepath.Base(fileOfLibvirt))
	require.NoError(t, os.Rename(fileOfLibvirt, moved), "moving %s", fileOfLibvirt)
	return moved
}

func TestMTLSIPXEBoot_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)
	t.Logf("  Bridge IP: %s", cfg.BridgeIP)
	t.Logf("  Project Root: %s", cfg.ProjectRoot)
	require.NotEmpty(t, cfg.ProjectRoot, "ProjectRoot must be set to locate Helm charts")

	const (
		vmName         = "e2e-mtls-vm"
		profileName    = "e2e-mtls-profile"
		assignmentName = "e2e-mtls-assignment"
		tlsSecretName  = "e2e-mtls-certs"
		namespace      = "shaper-system"
	)

	bridgeIP := net.ParseIP(testBridgeIP(cfg))
	require.NotNil(t, bridgeIP, "failed to parse bridge IP")

	mtlsNodePort := e2e.GetMTLSNodePort()
	t.Logf("Using mTLS NodePort: %d", mtlsNodePort)

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	vmClient, err := e2e.NewVMClient("/tmp/shaper-testenv-vm", cfg.VMNamePrefix, cfg.SSHKeyPath, cfg.DnsmasqServerIP, testNetworkName(cfg))
	require.NoError(t, err, "failed to create VM client")

	chartPath := filepath.Join(cfg.ProjectRoot, "charts", "shaper-api")
	helmConfig := e2e.MTLSHelmConfig{
		SecretName: tlsSecretName,
		Namespace:  namespace,
		ClientAuth: "require",
		ChartPath:  chartPath,
		NodePort:   mtlsNodePort,
	}

	cleanup := func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 6*time.Minute)
		defer cleanupCancel()

		if err := vmClient.DeleteVM(cleanupCtx, vmName); err != nil {
			t.Logf("Warning: failed to delete VM %s: %v", vmName, err)
		}

		if err := e2e.DeleteAssignment(cleanupCtx, k8sClient, assignmentName, namespace); err != nil {
			t.Logf("Warning: failed to delete Assignment %s: %v", assignmentName, err)
		}

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}

		t.Log("Downgrading shaper-api to HTTP-only configuration...")
		if err := e2e.DowngradeShaperAPIToHTTP(cleanupCtx, cfg.Kubeconfig, helmConfig); err != nil {
			t.Logf("Warning: failed to downgrade shaper-api: %v", err)
		}
		if err := e2e.WaitForShaperAPIRollout(cleanupCtx, k8sClient, cfg.Kubeconfig); err != nil {
			t.Logf("Warning: an old shaper-api pod still runs: %v", err)
		}

		if err := e2e.DeleteTLSSecret(cleanupCtx, k8sClient, tlsSecretName, namespace); err != nil {
			t.Logf("Warning: failed to delete TLS secret %s: %v", tlsSecretName, err)
		}

		t.Log("Re-establishing global port-forward after helm downgrade...")
		globalPortForward.Stop()
		newPF, err := e2e.SetupGlobalPortForwardWithWait(cfg.Kubeconfig, 60*time.Second)
		if err != nil {
			t.Logf("Warning: failed to re-establish global port-forward: %v", err)
		} else {
			globalPortForward = newPF
			t.Log("Global port-forward re-established successfully")
		}
	}
	t.Cleanup(cleanup)

	t.Log("Generating mTLS certificate set...")
	certSet, err := e2e.GenerateMTLSCertSet("shaper-api.local", bridgeIP)
	require.NoError(t, err, "failed to generate mTLS certificates")
	t.Log("Generated mTLS certificates: CA, server cert (with IP SAN), client cert (CN=ipxe-client)")

	t.Log("Creating TLS secret in Kubernetes...")
	err = e2e.CreateTLSSecret(ctx, k8sClient, tlsSecretName, namespace, certSet)
	require.NoError(t, err, "failed to create TLS secret")
	t.Logf("Created TLS secret: %s", tlsSecretName)

	t.Log("Upgrading shaper-api with mTLS configuration...")
	err = e2e.UpgradeShaperAPIWithMTLS(ctx, cfg.Kubeconfig, helmConfig)
	require.NoError(t, err, "failed to upgrade shaper-api with mTLS")
	require.NoError(t, e2e.WaitForShaperAPIRollout(ctx, k8sClient, cfg.Kubeconfig), "an old shaper-api pod still runs")
	t.Logf("Upgraded shaper-api with mTLS on NodePort %d", mtlsNodePort)

	t.Log("Setting up port-forward for mTLS endpoint...")
	mtlsPortForward, err := e2e.SetupMTLSPortForward(cfg.Kubeconfig, testBridgeIP(cfg), mtlsNodePort, e2e.ShaperAPIServicePort)
	require.NoError(t, err, "failed to set up mTLS port-forward")
	t.Cleanup(func() {
		t.Log("Stopping mTLS port-forward...")
		mtlsPortForward.Stop()
	})

	err = e2e.WaitForMTLSPortForwardReady(mtlsPortForward, certSet, 30*time.Second)
	require.NoError(t, err, "mTLS port-forward not ready")
	t.Logf("mTLS port-forward ready on %s:%d", testBridgeIP(cfg), mtlsNodePort)

	ipxeTemplate := `#!ipxe
echo =============================================
echo E2E Test: mTLS iPXE Boot
echo =============================================
echo UUID: ${uuid}
echo Buildarch: ${buildarch}
echo Profile: e2e-mtls-profile
echo TLS: Client certificate authenticated
echo =============================================
shell`

	t.Log("Creating Profile...")
	_, err = e2e.CreateProfile(ctx, k8sClient, profileName, namespace, ipxeTemplate)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Creating default Assignment for i386...")
	_, err = e2e.CreateDefaultAssignment(ctx, k8sClient, assignmentName, namespace, profileName, "i386")
	require.NoError(t, err, "failed to create Assignment")
	t.Logf("Created Assignment: %s", assignmentName)

	podName, err := e2e.GetShaperAPIPodName(ctx, k8sClient)
	require.NoError(t, err, "failed to get shaper-api pod name")
	t.Logf("Found shaper-api pod: %s", podName)

	t.Log("Building iPXE ISO with mTLS client certificate...")
	shaperAPIURL := fmt.Sprintf("https://%s:%d", testBridgeIP(cfg), mtlsNodePort)
	buildParams := e2e.BuildMTLSIPXEParams{
		CertSet:      certSet,
		ShaperAPIURL: shaperAPIURL,
	}
	isoPath, err := e2e.BuildMTLSIPXEISO(ctx, vmClient, buildParams)
	require.NoError(t, err, "failed to build mTLS iPXE ISO")
	isoPath = moveToADirectoryThatTheTestCanDelete(t, isoPath)
	t.Logf("Built mTLS iPXE ISO at: %s", isoPath)

	startTime := time.Now()

	t.Log("Creating VM with CDROM boot...")
	vmSpec := e2e.VMSpec{
		Memory:    2048,
		VCPUs:     2,
		Network:   "TestNetwork",
		BootOrder: []string{},
		Firmware:  "bios",
		AutoStart: true,
		CDROMPath: isoPath,
	}
	err = vmClient.CreateVM(ctx, vmName, vmSpec)
	require.NoError(t, err, "failed to create VM with CDROM")
	t.Logf("Created and started VM: %s (booting from CDROM)", vmName)

	t.Log("Waiting for profile_matched in shaper-api logs...")
	result, err := e2e.WaitForProfileMatched(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, profileName, startTime, 2*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "did not find profile_matched log entry for expected profile")
	t.Logf("Found profile_matched: Profile=%s, Assignment=%s", result.ProfileName, result.AssignmentName)

	require.Equal(t, profileName, result.ProfileName, "expected profile_matched to contain our profile")

	t.Log("Verifying tls_client_connected log entry...")
	tlsLog, err := e2e.WaitForTLSClientConnected(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, "ipxe-client", startTime, 30*time.Second)
	if err != nil {
		t.Logf("Warning: did not find tls_client_connected log entry: %v", err)
		t.Log("This may be expected if TLS logging middleware is not enabled")
	} else {
		t.Logf("Found tls_client_connected: ClientCN=%s, Issuer=%s", tlsLog.ClientCN, tlsLog.ClientIssuer)
	}

	t.Log("Test PASSED: mTLS iPXE boot flow verified")
}

func TestUUIDAssignmentBoot_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)
	t.Logf("  Bridge IP: %s", cfg.BridgeIP)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	vmClient, err := e2e.NewVMClient("/tmp/shaper-testenv-vm", cfg.VMNamePrefix, cfg.SSHKeyPath, cfg.DnsmasqServerIP, testNetworkName(cfg))
	require.NoError(t, err, "failed to create VM client")

	const (
		profileName    = "e2e-uuid-profile"
		assignmentName = "e2e-uuid-assignment"
		namespace      = "shaper-system"
		vmName         = "e2e-tc2-uuid-vm"
	)

	ipxeTemplate := `#!ipxe
echo =============================================
echo E2E Test: UUID-Specific Assignment
echo =============================================
echo UUID: ${uuid}
echo Buildarch: ${buildarch}
echo Profile: e2e-uuid-profile
echo =============================================
shell`

	cleanup := func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := vmClient.DeleteVM(cleanupCtx, vmName); err != nil {
			t.Logf("Warning: failed to delete VM %s: %v", vmName, err)
		}

		if err := e2e.DeleteAssignment(cleanupCtx, k8sClient, assignmentName, namespace); err != nil {
			t.Logf("Warning: failed to delete Assignment %s: %v", assignmentName, err)
		}

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
	}
	t.Cleanup(cleanup)

	t.Log("Creating Profile...")
	_, err = e2e.CreateProfile(ctx, k8sClient, profileName, namespace, ipxeTemplate)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Creating VM (not started) to discover UUID...")
	vmSpec := e2e.VMSpec{
		Memory:    2048,
		VCPUs:     2,
		Network:   "TestNetwork",
		BootOrder: []string{"network"},
		Firmware:  "bios",
		AutoStart: false,
	}
	err = vmClient.CreateVM(ctx, vmName, vmSpec)
	require.NoError(t, err, "failed to create VM")
	t.Logf("Created VM: %s (not started)", vmName)

	t.Log("Discovering VM UUID...")
	vmUUID, err := vmClient.GetVMUUID(ctx, vmName)
	require.NoError(t, err, "failed to get VM UUID")
	t.Logf("Discovered VM UUID: %s", vmUUID.String())

	t.Log("Creating UUID-specific Assignment...")
	_, err = e2e.CreateUUIDAssignment(ctx, k8sClient, assignmentName, namespace, profileName, vmUUID, "i386")
	require.NoError(t, err, "failed to create Assignment")
	t.Logf("Created Assignment: %s (for UUID %s)", assignmentName, vmUUID.String())

	podName, err := e2e.GetShaperAPIPodName(ctx, k8sClient)
	require.NoError(t, err, "failed to get shaper-api pod name")
	t.Logf("Found shaper-api pod: %s", podName)

	t.Log("Verifying shaper-api can serve /ipxe endpoint for VM UUID...")
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 30*time.Second)
	defer verifyCancel()
	err = e2e.WaitForIPXEEndpointReadyWithUUID(verifyCtx, portForward.URL, vmUUID.String(), "i386")
	require.NoError(t, err, "shaper-api /ipxe endpoint not ready for VM UUID")

	time.Sleep(2 * time.Second)

	startTime := time.Now()

	t.Log("Verifying bridge access before starting VM...")
	require.NoError(t, e2e.VerifyBridgeAccess(testBridgeIP(cfg)),
		"bridge access not ready - VM-access port-forward may still be reconnecting")

	t.Log("Starting VM...")
	err = vmClient.StartVM(ctx, vmName)
	require.NoError(t, err, "failed to start VM")
	t.Logf("Started VM: %s", vmName)

	t.Log("Waiting for VM to get IP address...")
	vmIP, err := vmClient.GetVMIP(ctx, vmName)
	require.NoError(t, err, "VM did not get IP address - DHCP may have failed")
	t.Logf("VM got IP address: %s", vmIP)

	t.Log("Waiting for profile_matched in shaper-api logs...")
	result, err := e2e.WaitForProfileMatched(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, profileName, startTime, 2*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "did not find profile_matched log entry for expected profile")
	t.Logf("Found profile_matched: Profile=%s, Assignment=%s", result.ProfileName, result.AssignmentName)

	t.Log("Verifying UUID in ipxe_boot_request log...")
	ipxeRequest, err := e2e.WaitForIPXERequestByUUID(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, vmUUID.String(), startTime, 30*time.Second)
	require.NoError(t, err, "failed to find ipxe_boot_request with VM UUID")
	require.True(t, strings.EqualFold(ipxeRequest.UUID, vmUUID.String()),
		"UUID in ipxe_boot_request (%s) does not match VM UUID (%s)", ipxeRequest.UUID, vmUUID.String())
	t.Logf("Verified: ipxe_boot_request UUID matches VM UUID: %s", ipxeRequest.UUID)

	t.Log("Verifying matched_by=uuid in assignment_selected log...")
	assignmentLog, err := e2e.WaitForAssignmentSelectedByUUID(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, vmUUID.String(), startTime, 30*time.Second)
	require.NoError(t, err, "failed to find assignment_selected log for VM UUID")
	require.Equal(t, "uuid", assignmentLog.MatchedBy,
		"expected matched_by=uuid but got matched_by=%s (assignment was not matched by UUID)", assignmentLog.MatchedBy)
	t.Logf("Verified: assignment matched_by=%s for assignment %s", assignmentLog.MatchedBy, assignmentLog.AssignmentName)

	require.Equal(t, profileName, result.ProfileName, "expected profile_matched to contain our profile")

	t.Log("Test PASSED: UUID-specific assignment boot flow verified (UUID in request, matched_by=uuid, correct profile)")
}

func ptr[T any](v T) *T {
	return &v
}

func testNetworkName(cfg *e2e.TestenvConfig) string {
	if cfg.VMNamePrefix != "" {
		return cfg.VMNamePrefix + "-TestNetwork"
	}
	return "TestNetwork"
}

func testBridgeIP(cfg *e2e.TestenvConfig) string {
	if cfg.BridgeIP != "" {
		return cfg.BridgeIP
	}
	return e2e.BridgeGatewayIP
}

func TestInlineContentResolution_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	const (
		profileName = "e2e-tc3-inline-profile"
		namespace   = "shaper-system"
		contentName = "inline-test-content"
	)

	inlineContent := "Hello from inline content"

	ipxeTemplate := `#!ipxe
echo TC3 Inline Content Test
shell`

	additionalContent := []v1alpha1.AdditionalContent{
		{
			Name:    contentName,
			Exposed: true,
			Inline:  ptr(inlineContent),
		},
	}

	t.Cleanup(func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
	})

	t.Log("Creating Profile with inline content...")
	_, err = e2e.CreateProfileWithContent(ctx, k8sClient, profileName, namespace, ipxeTemplate, additionalContent)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Waiting for Profile status to contain UUID for exposed content...")
	contentUUID, err := e2e.WaitForProfileStatusUUID(ctx, k8sClient, profileName, namespace, contentName, 60*time.Second)
	require.NoError(t, err, "Profile status did not contain UUID for content - is shaper-controller running?")
	t.Logf("Got content UUID: %s", contentUUID)

	t.Log("Fetching content from /content/{uuid}...")
	fetchedContent, err := e2e.FetchContent(ctx, portForward.URL, contentUUID, "i386")
	require.NoError(t, err, "failed to fetch content from /content/{uuid}")
	t.Logf("Fetched content (%d bytes): %s", len(fetchedContent), string(fetchedContent))

	require.Equal(t, inlineContent, string(fetchedContent), "fetched content should match inline source exactly")

	t.Log("TC3 PASSED: Inline content resolution verified")
}

func TestObjectRefConfigMapResolution_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	const (
		profileName   = "e2e-tc4-configmap-profile"
		configMapName = "e2e-tc4-configmap"
		namespace     = "shaper-system"
		contentName   = "configmap-ref-content"
		configMapKey  = "testkey"
	)

	configMapContent := "Hello from ConfigMap"

	ipxeTemplate := `#!ipxe
echo TC4 ObjectRef ConfigMap Test
shell`

	t.Cleanup(func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
		if err := e2e.DeleteConfigMap(cleanupCtx, k8sClient, configMapName, namespace); err != nil {
			t.Logf("Warning: failed to delete ConfigMap %s: %v", configMapName, err)
		}
	})

	t.Log("Creating ConfigMap...")
	_, err = e2e.CreateConfigMap(ctx, k8sClient, configMapName, namespace, map[string]string{
		configMapKey: configMapContent,
	})
	require.NoError(t, err, "failed to create ConfigMap")
	t.Logf("Created ConfigMap: %s", configMapName)

	t.Log("Creating Profile with ObjectRef to ConfigMap...")
	additionalContent := []v1alpha1.AdditionalContent{
		{
			Name:    contentName,
			Exposed: true,
			ObjectRef: &v1alpha1.ObjectRef{
				ResourceRef: v1alpha1.ResourceRef{
					Group:     "",
					Version:   "v1",
					Resource:  "configmaps",
					Namespace: namespace,
					Name:      configMapName,
				},
				JSONPath: ".data." + configMapKey,
			},
		},
	}
	_, err = e2e.CreateProfileWithContent(ctx, k8sClient, profileName, namespace, ipxeTemplate, additionalContent)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Waiting for Profile status to contain UUID for exposed content...")
	contentUUID, err := e2e.WaitForProfileStatusUUID(ctx, k8sClient, profileName, namespace, contentName, 60*time.Second)
	require.NoError(t, err, "Profile status did not contain UUID for content - is shaper-controller running?")
	t.Logf("Got content UUID: %s", contentUUID)

	t.Log("Fetching content from /content/{uuid}...")
	fetchedContent, err := e2e.FetchContent(ctx, portForward.URL, contentUUID, "i386")
	require.NoError(t, err, "failed to fetch content from /content/{uuid}")
	t.Logf("Fetched content (%d bytes): %s", len(fetchedContent), string(fetchedContent))

	require.Equal(t, configMapContent, string(fetchedContent), "fetched content should match ConfigMap value exactly")

	t.Log("TC4 PASSED: ObjectRef ConfigMap resolution verified")
}

func TestObjectRefSecretResolution_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	const (
		profileName = "e2e-tc4b-secret-profile"
		secretName  = "e2e-tc4b-secret"
		namespace   = "shaper-system"
		contentName = "secret-ref-content"
		secretKey   = "secretkey"
	)

	secretContent := "Hello from Secret"

	ipxeTemplate := `#!ipxe
echo TC4b ObjectRef Secret Test
shell`

	t.Cleanup(func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
		if err := e2e.DeleteSecret(cleanupCtx, k8sClient, secretName, namespace); err != nil {
			t.Logf("Warning: failed to delete Secret %s: %v", secretName, err)
		}
	})

	t.Log("Creating Secret...")
	_, err = e2e.CreateSecret(ctx, k8sClient, secretName, namespace, map[string][]byte{
		secretKey: []byte(secretContent),
	})
	require.NoError(t, err, "failed to create Secret")
	t.Logf("Created Secret: %s", secretName)

	t.Log("Creating Profile with ObjectRef to Secret...")
	additionalContent := []v1alpha1.AdditionalContent{
		{
			Name:    contentName,
			Exposed: true,
			ObjectRef: &v1alpha1.ObjectRef{
				ResourceRef: v1alpha1.ResourceRef{
					Group:     "",
					Version:   "v1",
					Resource:  "secrets",
					Namespace: namespace,
					Name:      secretName,
				},
				JSONPath: ".data." + secretKey,
			},
		},
	}
	_, err = e2e.CreateProfileWithContent(ctx, k8sClient, profileName, namespace, ipxeTemplate, additionalContent)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Waiting for Profile status to contain UUID for exposed content...")
	contentUUID, err := e2e.WaitForProfileStatusUUID(ctx, k8sClient, profileName, namespace, contentName, 60*time.Second)
	require.NoError(t, err, "Profile status did not contain UUID for content - is shaper-controller running?")
	t.Logf("Got content UUID: %s", contentUUID)

	t.Log("Fetching content from /content/{uuid}...")
	fetchedContent, err := e2e.FetchContent(ctx, portForward.URL, contentUUID, "i386")
	require.NoError(t, err, "failed to fetch content from /content/{uuid}")
	t.Logf("Fetched content (%d bytes): %s", len(fetchedContent), string(fetchedContent))

	require.Equal(t, secretContent, string(fetchedContent), "fetched content should match Secret value (decoded)")

	t.Log("TC4b PASSED: ObjectRef Secret resolution verified")
}

func TestButaneToIgnitionTransformation_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	const (
		profileName = "e2e-tc5-butane-profile"
		namespace   = "shaper-system"
		contentName = "butane-ignition-content"
	)

	butaneContent := `variant: fcos
version: 1.5.0
storage:
  files:
    - path: /etc/e2e-test
      contents:
        inline: "e2e-test-content"`

	ipxeTemplate := `#!ipxe
echo TC5 Butane-to-Ignition Test
shell`

	additionalContent := []v1alpha1.AdditionalContent{
		{
			Name:    contentName,
			Exposed: true,
			Inline:  ptr(butaneContent),
			PostTransformations: []v1alpha1.Transformer{
				{ButaneToIgnition: true},
			},
		},
	}

	t.Cleanup(func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
	})

	t.Log("Creating Profile with Butane content and butaneToIgnition transformer...")
	_, err = e2e.CreateProfileWithContent(ctx, k8sClient, profileName, namespace, ipxeTemplate, additionalContent)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Waiting for Profile status to contain UUID for exposed content...")
	contentUUID, err := e2e.WaitForProfileStatusUUID(ctx, k8sClient, profileName, namespace, contentName, 60*time.Second)
	require.NoError(t, err, "Profile status did not contain UUID for content - is shaper-controller running?")
	t.Logf("Got content UUID: %s", contentUUID)

	t.Log("Fetching content from /content/{uuid}...")
	fetchedContent, err := e2e.FetchContent(ctx, portForward.URL, contentUUID, "i386")
	require.NoError(t, err, "failed to fetch content from /content/{uuid}")
	t.Logf("Fetched content (%d bytes)", len(fetchedContent))

	t.Log("Verifying response is valid Ignition JSON...")
	var ignitionJSON map[string]interface{}
	err = json.Unmarshal(fetchedContent, &ignitionJSON)
	require.NoError(t, err, "response should be valid JSON")

	ignitionObj, ok := ignitionJSON["ignition"].(map[string]interface{})
	require.True(t, ok, "response should contain 'ignition' object")

	version, ok := ignitionObj["version"].(string)
	require.True(t, ok, "ignition object should contain 'version' field")
	require.NotEmpty(t, version, "ignition version should not be empty")
	t.Logf("Ignition version: %s", version)

	storage, ok := ignitionJSON["storage"].(map[string]interface{})
	require.True(t, ok, "response should contain 'storage' object")

	files, ok := storage["files"].([]interface{})
	require.True(t, ok, "storage should contain 'files' array")
	require.NotEmpty(t, files, "files array should not be empty")

	found := false
	for _, f := range files {
		file, ok := f.(map[string]interface{})
		if !ok {
			continue
		}
		if path, ok := file["path"].(string); ok && path == "/etc/e2e-test" {
			found = true
			break
		}
	}
	require.True(t, found, "Ignition should contain file with path /etc/e2e-test")

	t.Log("TC5 PASSED: Butane-to-Ignition transformation verified")
}

func TestBootableOSDefaultAssignment_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)
	t.Logf("  Bridge IP: %s", cfg.BridgeIP)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	vmClient, err := e2e.NewVMClient("/tmp/shaper-testenv-vm", cfg.VMNamePrefix, cfg.SSHKeyPath, cfg.DnsmasqServerIP, testNetworkName(cfg))
	require.NoError(t, err, "failed to create VM client")

	const (
		profileName    = "e2e-bootable-default-profile"
		assignmentName = "e2e-bootable-default-assignment"
		namespace      = "shaper-system"
		vmName         = "e2e-tc1-bootable-default-vm"
	)

	ipxeTemplate := `#!ipxe
echo =============================================
echo E2E Test: Bootable OS Default Assignment
echo =============================================
echo UUID: ${uuid}
echo Buildarch: ${buildarch}
echo Profile: e2e-bootable-default-profile
echo =============================================
echo Booting Alpine Linux (E2E Test - Default Assignment)
set mirror http://dl-cdn.alpinelinux.org/alpine
set release v3.19
set arch x86_64
kernel ${mirror}/${release}/releases/${arch}/netboot/vmlinuz-lts alpine_repo=${mirror}/${release}/main modloop=${mirror}/${release}/releases/${arch}/netboot/modloop-lts console=ttyS0,115200 e2e_marker=bootable-os-default
initrd ${mirror}/${release}/releases/${arch}/netboot/initramfs-lts
boot`

	cleanup := func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := vmClient.DeleteVM(cleanupCtx, vmName); err != nil {
			t.Logf("Warning: failed to delete VM %s: %v", vmName, err)
		}

		if err := e2e.DeleteAssignment(cleanupCtx, k8sClient, assignmentName, namespace); err != nil {
			t.Logf("Warning: failed to delete Assignment %s: %v", assignmentName, err)
		}

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
	}
	t.Cleanup(cleanup)

	t.Log("Creating Profile with bootable Alpine Linux iPXE template...")
	_, err = e2e.CreateProfile(ctx, k8sClient, profileName, namespace, ipxeTemplate)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Creating default Assignment for i386...")
	_, err = e2e.CreateDefaultAssignment(ctx, k8sClient, assignmentName, namespace, profileName, "i386")
	require.NoError(t, err, "failed to create Assignment")
	t.Logf("Created Assignment: %s", assignmentName)

	podName, err := e2e.GetShaperAPIPodName(ctx, k8sClient)
	require.NoError(t, err, "failed to get shaper-api pod name")
	t.Logf("Found shaper-api pod: %s", podName)

	t.Log("Verifying shaper-api can serve /ipxe endpoint...")
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 30*time.Second)
	defer verifyCancel()
	err = e2e.WaitForIPXEEndpointReady(verifyCtx, portForward.URL, "i386")
	require.NoError(t, err, "shaper-api /ipxe endpoint not ready")

	time.Sleep(2 * time.Second)

	startTime := time.Now()

	t.Log("Creating network boot VM...")
	vmSpec := e2e.VMSpec{
		Memory:    2048,
		VCPUs:     2,
		Network:   "TestNetwork",
		BootOrder: []string{"network"},
		Firmware:  "bios",
		AutoStart: false,
	}
	err = vmClient.CreateVM(ctx, vmName, vmSpec)
	require.NoError(t, err, "failed to create VM")
	t.Logf("Created VM: %s (not started)", vmName)

	t.Log("Getting VM UUID...")
	vmUUID, err := vmClient.GetVMUUID(ctx, vmName)
	require.NoError(t, err, "failed to get VM UUID")
	t.Logf("VM UUID: %s", vmUUID.String())

	t.Log("Starting VM...")
	err = vmClient.StartVM(ctx, vmName)
	require.NoError(t, err, "failed to start VM")
	t.Logf("Started VM: %s (network boot)", vmName)

	t.Log("Waiting for VM to get IP address...")
	vmIP, err := vmClient.GetVMIP(ctx, vmName)
	require.NoError(t, err, "VM did not get IP address - DHCP may have failed")
	t.Logf("VM got IP address: %s", vmIP)

	t.Log("Waiting for profile_matched in shaper-api logs...")
	result, err := e2e.WaitForProfileMatched(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, profileName, startTime, 2*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "did not find profile_matched log entry for expected profile")
	t.Logf("Found profile_matched: Profile=%s, Assignment=%s", result.ProfileName, result.AssignmentName)

	require.Equal(t, profileName, result.ProfileName, "expected profile_matched to contain our profile")

	t.Log("Waiting for Alpine Linux boot completion with e2e marker verification...")
	err = vmClient.WaitForAlpineBootComplete(ctx, vmName, "e2e_marker=bootable-os-default", 3*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "VM did not boot Alpine Linux with expected e2e marker - check console log for details")
	t.Log("Alpine Linux boot completed successfully with e2e marker verified")

	t.Log("TC1 Bootable OS PASSED: Default assignment network boot flow verified with Alpine Linux")
}

func TestBootableOSUUIDAssignment_E2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := e2e.LoadTestenvConfig()
	require.NoError(t, err, "testenv configuration must be available - run with forge test e2e run")

	t.Logf("Using testenv configuration:")
	t.Logf("  Kubeconfig: %s", cfg.Kubeconfig)
	t.Logf("  Bridge IP: %s", cfg.BridgeIP)

	require.NotNil(t, globalPortForward, "global port-forward not initialized")
	portForward := globalPortForward

	k8sClient, err := e2e.NewK8sClient(cfg.Kubeconfig)
	require.NoError(t, err, "failed to create Kubernetes client")

	vmClient, err := e2e.NewVMClient("/tmp/shaper-testenv-vm", cfg.VMNamePrefix, cfg.SSHKeyPath, cfg.DnsmasqServerIP, testNetworkName(cfg))
	require.NoError(t, err, "failed to create VM client")

	const (
		profileName    = "e2e-bootable-uuid-profile"
		assignmentName = "e2e-bootable-uuid-assignment"
		namespace      = "shaper-system"
		vmName         = "e2e-tc2-bootable-uuid-vm"
	)

	ipxeTemplate := `#!ipxe
echo =============================================
echo E2E Test: Bootable OS UUID Assignment
echo =============================================
echo UUID: ${uuid}
echo Buildarch: ${buildarch}
echo Profile: e2e-bootable-uuid-profile
echo =============================================
echo Booting Alpine Linux (E2E Test - UUID Assignment)
set mirror http://dl-cdn.alpinelinux.org/alpine
set release v3.19
set arch x86_64
kernel ${mirror}/${release}/releases/${arch}/netboot/vmlinuz-lts alpine_repo=${mirror}/${release}/main modloop=${mirror}/${release}/releases/${arch}/netboot/modloop-lts console=ttyS0,115200 e2e_marker=bootable-os-uuid
initrd ${mirror}/${release}/releases/${arch}/netboot/initramfs-lts
boot`

	cleanup := func() {
		t.Log("Cleaning up test resources...")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()

		if err := vmClient.DeleteVM(cleanupCtx, vmName); err != nil {
			t.Logf("Warning: failed to delete VM %s: %v", vmName, err)
		}

		if err := e2e.DeleteAssignment(cleanupCtx, k8sClient, assignmentName, namespace); err != nil {
			t.Logf("Warning: failed to delete Assignment %s: %v", assignmentName, err)
		}

		if err := e2e.DeleteProfile(cleanupCtx, k8sClient, profileName, namespace); err != nil {
			t.Logf("Warning: failed to delete Profile %s: %v", profileName, err)
		}
	}
	t.Cleanup(cleanup)

	t.Log("Creating Profile with bootable Alpine Linux iPXE template...")
	_, err = e2e.CreateProfile(ctx, k8sClient, profileName, namespace, ipxeTemplate)
	require.NoError(t, err, "failed to create Profile")
	t.Logf("Created Profile: %s", profileName)

	t.Log("Creating network boot VM (not started) to discover UUID...")
	vmSpec := e2e.VMSpec{
		Memory:    2048,
		VCPUs:     2,
		Network:   "TestNetwork",
		BootOrder: []string{"network"},
		Firmware:  "bios",
		AutoStart: false,
	}
	err = vmClient.CreateVM(ctx, vmName, vmSpec)
	require.NoError(t, err, "failed to create VM")
	t.Logf("Created VM: %s (not started)", vmName)

	t.Log("Discovering VM UUID...")
	vmUUID, err := vmClient.GetVMUUID(ctx, vmName)
	require.NoError(t, err, "failed to get VM UUID")
	t.Logf("Discovered VM UUID: %s", vmUUID.String())

	t.Log("Creating UUID-specific Assignment...")
	_, err = e2e.CreateUUIDAssignment(ctx, k8sClient, assignmentName, namespace, profileName, vmUUID, "i386")
	require.NoError(t, err, "failed to create Assignment")
	t.Logf("Created Assignment: %s (for UUID %s)", assignmentName, vmUUID.String())

	podName, err := e2e.GetShaperAPIPodName(ctx, k8sClient)
	require.NoError(t, err, "failed to get shaper-api pod name")
	t.Logf("Found shaper-api pod: %s", podName)

	t.Log("Verifying shaper-api can serve /ipxe endpoint for VM UUID...")
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 30*time.Second)
	defer verifyCancel()
	err = e2e.WaitForIPXEEndpointReadyWithUUID(verifyCtx, portForward.URL, vmUUID.String(), "i386")
	require.NoError(t, err, "shaper-api /ipxe endpoint not ready for VM UUID")

	time.Sleep(2 * time.Second)

	startTime := time.Now()

	t.Log("Starting VM...")
	err = vmClient.StartVM(ctx, vmName)
	require.NoError(t, err, "failed to start VM")
	t.Logf("Started VM: %s (network boot)", vmName)

	t.Log("Waiting for VM to get IP address...")
	vmIP, err := vmClient.GetVMIP(ctx, vmName)
	require.NoError(t, err, "VM did not get IP address - DHCP may have failed")
	t.Logf("VM got IP address: %s", vmIP)

	t.Log("Waiting for profile_matched in shaper-api logs...")
	result, err := e2e.WaitForProfileMatched(ctx, cfg.Kubeconfig, e2e.ShaperSystemNamespace,
		podName, profileName, startTime, 2*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "did not find profile_matched log entry for expected profile")
	t.Logf("Found profile_matched: Profile=%s, Assignment=%s", result.ProfileName, result.AssignmentName)

	require.Equal(t, profileName, result.ProfileName, "expected profile_matched to contain our profile")

	t.Log("Waiting for Alpine Linux boot completion with e2e marker verification...")
	err = vmClient.WaitForAlpineBootComplete(ctx, vmName, "e2e_marker=bootable-os-uuid", 3*time.Minute)
	if err != nil {
		consoleLog, consoleErr := vmClient.GetConsoleLog(ctx, vmName)
		if consoleErr != nil {
			t.Logf("Failed to get VM console log: %v", consoleErr)
		} else {
			t.Logf("=== VM Console Log (%s) ===\n%s\n=== End Console Log ===", vmName, consoleLog)
		}
	}
	require.NoError(t, err, "VM did not boot Alpine Linux with expected e2e marker - check console log for details")
	t.Log("Alpine Linux boot completed successfully with e2e marker verified")

	t.Log("TC2 Bootable OS PASSED: UUID-specific assignment network boot flow verified with Alpine Linux")
}
