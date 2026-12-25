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
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

const (
	ShaperAPIServicePort = 30443

	BridgeGatewayIP = "192.168.100.1"
)

var ShaperAPINodePort = GetShaperAPINodePort()

func GetShaperAPINodePort() int {
	if v := os.Getenv("PORTALLOC_SHAPER_E2E_API"); v != "" {
		port, err := strconv.Atoi(v)
		if err == nil {
			return port
		}
	}
	return 30080
}

func GetMTLSNodePort() int {
	if v := os.Getenv("PORTALLOC_SHAPER_E2E_MTLS"); v != "" {
		port, err := strconv.Atoi(v)
		if err == nil {
			return port
		}
	}
	return 30443
}

var (
	ErrPortForwardStart    = errors.New("failed to start port-forward")
	ErrPortForwardNotReady = errors.New("port-forward not ready")
	ErrContentFetch        = errors.New("failed to fetch content")

	errPortForwardStopped = errors.New("port-forward stopped")
)

type PortForward struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	cancel context.CancelFunc
	Port   int
	URL    string

	args         []string
	shortestWait time.Duration
	stopCh       chan struct{}
	doneCh       chan struct{}
	stderr       io.Writer
}

func startPortForward(kubeconfig, scheme, listenAddr string, localPort, servicePort int) (*PortForward, error) {
	pf := newPortForward(kubeconfig, scheme, listenAddr, localPort, servicePort)
	if err := pf.start(); err != nil {
		return nil, errors.Join(ErrPortForwardStart, err)
	}
	return pf, nil
}

func newPortForward(kubeconfig, scheme, listenAddr string, localPort, servicePort int) *PortForward {
	return &PortForward{
		Port: localPort,
		URL:  fmt.Sprintf("%s://%s:%d", scheme, listenAddr, localPort),
		args: []string{
			"--kubeconfig", kubeconfig,
			"port-forward",
			"--address", listenAddr,
			"-n", ShaperSystemNamespace,
			"svc/shaper-api",
			fmt.Sprintf("%d:%d", localPort, servicePort),
		},
		shortestWait: 2 * time.Second,
		stopCh:       make(chan struct{}),
		doneCh:       make(chan struct{}),
		stderr:       os.Stderr,
	}
}

func (pf *PortForward) start() error {
	if err := pf.startKubectl(); err != nil {
		return err
	}
	go pf.restartWhenKubectlEnds()
	return nil
}

func (pf *PortForward) startKubectl() error {
	pf.mu.Lock()
	defer pf.mu.Unlock()

	if pf.isStopped() {
		return errPortForwardStopped
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "kubectl", pf.args...)
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	if pf.cancel != nil {
		pf.cancel()
	}
	pf.cmd, pf.cancel = cmd, cancel
	return nil
}

func (pf *PortForward) isStopped() bool {
	select {
	case <-pf.stopCh:
		return true
	default:
		return false
	}
}

func (pf *PortForward) Stop() {
	pf.mu.Lock()
	if !pf.isStopped() {
		close(pf.stopCh)
	}
	pf.cancel()
	pf.mu.Unlock()

	<-pf.doneCh
}

func (pf *PortForward) restartWhenKubectlEnds() {
	defer close(pf.doneCh)
	const (
		maxBackoff      = 30 * time.Second
		stableThreshold = 30 * time.Second
	)
	backoff := pf.shortestWait

	for {
		startedAt := time.Now()
		_ = pf.cmd.Wait()
		if time.Since(startedAt) >= stableThreshold {
			backoff = pf.shortestWait
		}

		for isRunning := false; !isRunning; {
			select {
			case <-time.After(backoff):
			case <-pf.stopCh:
				return
			}

			err := pf.startOnFreePort()
			if err == nil {
				_, _ = fmt.Fprintf(pf.stderr, "port-forward auto-reconnect: restarted (PID %d)\n", pf.cmd.Process.Pid)
				isRunning = true
				continue
			}
			if errors.Is(err, errPortForwardStopped) {
				return
			}
			_, _ = fmt.Fprintf(pf.stderr, "port-forward auto-reconnect: %v, next attempt after %v\n", err, backoff)
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

func (pf *PortForward) startOnFreePort() error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", pf.Port))
	if err != nil {
		return fmt.Errorf("port %d in use: %w", pf.Port, err)
	}
	_ = listener.Close()
	return pf.startKubectl()
}

func SetupGlobalPortForward(kubeconfig string) (*PortForward, error) {
	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return nil, errors.Join(ErrPortForwardStart, fmt.Errorf("failed to find available port: %w", err))
	}
	localPort := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	return startPortForward(kubeconfig, "http", "localhost", localPort, ShaperAPIServicePort)
}

func SetupVMAccessPortForward(kubeconfig, listenAddr string) (*PortForward, error) {
	return startPortForward(kubeconfig, "http", listenAddrOrAll(listenAddr), ShaperAPINodePort, ShaperAPIServicePort)
}

func SetupMTLSPortForward(kubeconfig, listenAddr string, localPort, servicePort int) (*PortForward, error) {
	return startPortForward(kubeconfig, "https", listenAddrOrAll(listenAddr), localPort, servicePort)
}

func listenAddrOrAll(listenAddr string) string {
	if listenAddr == "" {
		return "0.0.0.0"
	}
	return listenAddr
}

func SetupGlobalPortForwardWithWait(kubeconfig string, timeout time.Duration) (*PortForward, error) {
	pf, err := SetupGlobalPortForward(kubeconfig)
	if err != nil {
		return nil, err
	}

	if err := WaitForPortForwardReady(pf, timeout); err != nil {
		pf.Stop()
		return nil, err
	}

	return pf, nil
}

func WaitForPortForwardReady(pf *PortForward, timeout time.Duration) error {
	return waitForBootScript(&http.Client{Timeout: 2 * time.Second}, pf.URL, timeout)
}

func WaitForMTLSPortForwardReady(pf *PortForward, certs *MTLSCertSet, timeout time.Duration) error {
	clientCert, err := tls.X509KeyPair(certs.ClientCert, certs.ClientKey)
	if err != nil {
		return errors.Join(ErrPortForwardNotReady, fmt.Errorf("reading the client certificate: %w", err))
	}
	serverCAs := x509.NewCertPool()
	if !serverCAs.AppendCertsFromPEM(certs.CACert) {
		return errors.Join(ErrPortForwardNotReady, errors.New("reading the CA certificate: no certificate found"))
	}

	return waitForBootScript(&http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				Certificates: []tls.Certificate{clientCert},
				RootCAs:      serverCAs,
				MinVersion:   tls.VersionTLS12,
			},
		},
	}, pf.URL, timeout)
}

func VerifyBridgeAccess(bridgeIP string) error {
	if bridgeIP == "" {
		bridgeIP = BridgeGatewayIP
	}
	return waitForBootScript(&http.Client{Timeout: 5 * time.Second},
		fmt.Sprintf("http://%s:%d", bridgeIP, ShaperAPINodePort), 30*time.Second)
}

func waitForBootScript(client *http.Client, baseURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	var lastErr error
	for time.Now().Before(deadline) {
		if lastErr = getBootScript(client, baseURL); lastErr == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}

	return errors.Join(ErrPortForwardNotReady,
		fmt.Errorf("timeout after %v waiting for shaper-api at %s: %w", timeout, baseURL, lastErr))
}

func getBootScript(client *http.Client, baseURL string) error {
	resp, err := client.Get(baseURL + "/boot.ipxe")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("got status %d", resp.StatusCode)
	}
	return nil
}

func WaitForIPXEEndpointReady(ctx context.Context, baseURL, buildarch string) error {
	uuidWithoutOwnAssignment := "00000000-0000-0000-0000-000000000001"
	return WaitForIPXEEndpointReadyWithUUID(ctx, baseURL, uuidWithoutOwnAssignment, buildarch)
}

func WaitForIPXEEndpointReadyWithUUID(ctx context.Context, baseURL, vmUUID, buildarch string) error {
	client := &http.Client{Timeout: 5 * time.Second}
	pollInterval := 1 * time.Second
	url := fmt.Sprintf("%s/ipxe?uuid=%s&buildarch=%s", baseURL, vmUUID, buildarch)

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("timeout waiting for /ipxe endpoint to be ready at %s", url)
		default:
		}

		resp, err := client.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if resp.StatusCode == http.StatusOK {
				if len(body) > 0 && string(body[:6]) == "#!ipxe" {
					return nil
				}
			}
		}

		time.Sleep(pollInterval)
	}
}

func FetchContent(ctx context.Context, baseURL, uuid, buildarch string) ([]byte, error) {
	url := fmt.Sprintf("%s/content/%s?buildarch=%s", baseURL, uuid, buildarch)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.Join(ErrContentFetch, err)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.Join(ErrContentFetch, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errors.Join(ErrContentFetch, err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, errors.Join(ErrContentFetch, fmt.Errorf("got status %d for %s", resp.StatusCode, url))
	}

	return body, nil
}
