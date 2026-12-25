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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/google/uuid"
)

var (
	ErrVMClientCreate = errors.New("failed to create VMClient")
	ErrVMCreate       = errors.New("failed to create VM")
	ErrVMDelete       = errors.New("failed to delete VM")
	ErrVMGetIP        = errors.New("failed to get VM IP address")
	ErrVMStart        = errors.New("failed to start VM")
	ErrBootTimeout    = errors.New("boot timeout")
)

type VMSpec struct {
	Memory    int
	VCPUs     int
	Network   string
	BootOrder []string
	Firmware  string
	AutoStart bool
	CDROMPath string
}

type VMClient struct {
	stateDir    string
	namePrefix  string
	sshKeyPath  string
	dnsmasqIP   string
	networkName string
}

func NewVMClient(stateDir, namePrefix, sshKeyPath, dnsmasqIP, networkName string) (*VMClient, error) {
	if stateDir == "" {
		stateDir = "/tmp/shaper-testenv-vm"
	}
	if sshKeyPath == "" {
		sshKeyPath = fmt.Sprintf("%s/keys/VmSsh", stateDir)
	}
	if dnsmasqIP == "" {
		dnsmasqIP = "192.168.100.2"
	}
	if networkName == "" {
		networkName = "TestNetwork"
	}
	return &VMClient{
		stateDir:    stateDir,
		namePrefix:  namePrefix,
		sshKeyPath:  sshKeyPath,
		dnsmasqIP:   dnsmasqIP,
		networkName: networkName,
	}, nil
}

func (c *VMClient) prefixedVMName(name string) string {
	if c.namePrefix == "" {
		return name
	}
	return c.namePrefix + "-" + name
}

func (c *VMClient) CreateVM(ctx context.Context, name string, spec VMSpec) error {
	spec.Network = c.networkName

	_ = c.DeleteVM(ctx, name)

	consolePath := c.GetConsolePath(name)
	virshName := c.prefixedVMName(name)
	xml, err := c.generateVMXML(virshName, consolePath, spec)
	if err != nil {
		return errors.Join(ErrVMCreate, err)
	}

	xmlPath := filepath.Join(c.stateDir, virshName+".xml")
	if err := errors.Join(
		os.MkdirAll(c.stateDir, 0o755),
		os.WriteFile(xmlPath, []byte(xml), 0o600),
		createConsoleLogReadableForThisUser(consolePath),
	); err != nil {
		return errors.Join(ErrVMCreate, err)
	}

	defineCmd := exec.CommandContext(ctx, "virsh", "define", xmlPath)
	if output, err := defineCmd.CombinedOutput(); err != nil {
		return errors.Join(ErrVMCreate, errors.New(string(output)), err)
	}

	if spec.AutoStart {
		if err := c.StartVM(ctx, name); err != nil {
			return err
		}
	}

	return nil
}

func createConsoleLogReadableForThisUser(path string) error {
	return os.WriteFile(path, nil, 0o600)
}

func (c *VMClient) StartVM(ctx context.Context, name string) error {
	cmd := exec.CommandContext(ctx, "virsh", "start", c.prefixedVMName(name))
	if output, err := cmd.CombinedOutput(); err != nil {
		return errors.Join(ErrVMStart, errors.New(string(output)), err)
	}
	return nil
}

func (c *VMClient) DeleteVM(ctx context.Context, name string) error {
	virshName := c.prefixedVMName(name)

	destroyCmd := exec.CommandContext(ctx, "virsh", "destroy", virshName)
	_ = destroyCmd.Run()

	time.Sleep(1 * time.Second)

	cmd := exec.CommandContext(ctx, "virsh", "undefine", virshName, "--nvram")
	if _, err := cmd.CombinedOutput(); err != nil {
		cmd = exec.CommandContext(ctx, "virsh", "undefine", virshName)
		output, err := cmd.CombinedOutput()
		if err != nil {
			if strings.Contains(string(output), "Domain not found") ||
				strings.Contains(string(output), "failed to get domain") {
				return nil
			}
			return errors.Join(ErrVMDelete, errors.New(string(output)), err)
		}
	}

	return nil
}

func (c *VMClient) GetVMIP(ctx context.Context, name string) (string, error) {
	virshName := c.prefixedVMName(name)

	deadline := time.Now().Add(60 * time.Second)
	pollInterval := 2 * time.Second

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		ip, err := c.tryGetVMIP(ctx, virshName)
		if err == nil && ip != "" {
			return ip, nil
		}

		time.Sleep(pollInterval)
	}

	return "", errors.Join(ErrVMGetIP, errors.New("timeout waiting for VM IP"))
}

func (c *VMClient) tryGetVMIP(ctx context.Context, name string) (string, error) {
	cmd := exec.CommandContext(ctx, "virsh", "domifaddr", name)
	output, err := cmd.Output()
	if err == nil {
		lines := strings.Split(string(output), "\n")
		for _, line := range lines {
			fields := strings.Fields(line)
			if len(fields) >= 4 && fields[2] == "ipv4" {
				ipWithMask := fields[3]
				ip := strings.Split(ipWithMask, "/")[0]
				return ip, nil
			}
		}
	}

	mac, err := c.getVMMAC(ctx, name)
	if err != nil || mac == "" {
		return "", nil
	}

	ip, err := c.getIPFromDnsmasqLeases(ctx, mac)
	if err == nil && ip != "" {
		return ip, nil
	}

	return "", nil
}

func (c *VMClient) getVMMAC(ctx context.Context, name string) (string, error) {
	cmd := exec.CommandContext(ctx, "virsh", "domiflist", name)
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}

	lines := strings.Split(string(output), "\n")
	for _, line := range lines {
		if strings.Contains(line, "52:54:") {
			fields := strings.Fields(line)
			if len(fields) >= 5 {
				return fields[4], nil
			}
		}
	}

	return "", nil
}

func (c *VMClient) getIPFromDnsmasqLeases(ctx context.Context, mac string) (string, error) {
	cmd := exec.CommandContext(ctx, "ssh",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=5",
		"-i", c.sshKeyPath,
		fmt.Sprintf("ubuntu@%s", c.dnsmasqIP),
		"cat /var/lib/misc/dnsmasq.leases")
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}

	macLower := strings.ToLower(mac)
	lines := strings.Split(string(output), "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			leaseMAC := strings.ToLower(fields[1])
			if leaseMAC == macLower {
				return fields[2], nil
			}
		}
	}

	return "", nil
}

func (c *VMClient) GetVMUUID(ctx context.Context, name string) (uuid.UUID, error) {
	cmd := exec.CommandContext(ctx, "virsh", "domuuid", c.prefixedVMName(name))
	output, err := cmd.Output()
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to get VM UUID: %w", err)
	}
	return uuid.Parse(strings.TrimSpace(string(output)))
}

func (c *VMClient) GetConsolePath(name string) string {
	return filepath.Join(c.stateDir, c.prefixedVMName(name)+"-console.log")
}

func (c *VMClient) GetConsoleLog(_ context.Context, name string) (string, error) {
	output, err := os.ReadFile(c.GetConsolePath(name))
	if err != nil {
		return "", fmt.Errorf("failed to read console log: %w", err)
	}
	return string(output), nil
}

func (c *VMClient) WaitForBootComplete(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	pollInterval := 2 * time.Second

	bootMarkers := []string{
		"Linux version",
		"localhost login:",
		"Welcome to",
	}

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		log, err := c.GetConsoleLog(ctx, name)
		if err == nil {
			for _, marker := range bootMarkers {
				if strings.Contains(log, marker) {
					return nil
				}
			}
		}

		time.Sleep(pollInterval)
	}

	return errors.Join(ErrBootTimeout, fmt.Errorf("timeout after %v waiting for boot markers in console log", timeout))
}

func (c *VMClient) WaitForAlpineBootComplete(ctx context.Context, name string, e2eMarker string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	pollInterval := 2 * time.Second

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		log, err := c.GetConsoleLog(ctx, name)
		if err == nil {
			foundAlpineInit := strings.Contains(log, "Alpine Init")
			foundE2EMarker := strings.Contains(log, e2eMarker)

			if foundAlpineInit && foundE2EMarker {
				return nil
			}
		}

		time.Sleep(pollInterval)
	}

	var found, missing []string
	lastLog := "no console log available"

	log, err := c.GetConsoleLog(ctx, name)
	if err == nil && log != "" {
		if len(log) > 500 {
			lastLog = log[len(log)-500:]
		} else {
			lastLog = log
		}
		if strings.Contains(log, "Alpine Init") {
			found = append(found, "Alpine Init")
		} else {
			missing = append(missing, "Alpine Init")
		}
		if strings.Contains(log, e2eMarker) {
			found = append(found, e2eMarker)
		} else {
			missing = append(missing, e2eMarker)
		}
	} else {
		missing = append(missing, "Alpine Init", e2eMarker)
	}

	return errors.Join(ErrBootTimeout, fmt.Errorf(
		"boot timeout after %v: found=[%s] missing=[%s]; last console: %s",
		timeout,
		strings.Join(found, ", "),
		strings.Join(missing, ", "),
		lastLog,
	))
}

func (c *VMClient) WaitForDnsmasqServerReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		cmd := exec.CommandContext(ctx, "ssh",
			"-o", "StrictHostKeyChecking=no",
			"-o", "UserKnownHostsFile=/dev/null",
			"-o", "LogLevel=ERROR",
			"-o", "ConnectTimeout=5",
			"-i", c.sshKeyPath,
			fmt.Sprintf("ubuntu@%s", c.dnsmasqIP),
			"test -f /var/lib/tftpboot/undionly.kpxe && systemctl is-active dnsmasq")
		output, err := cmd.CombinedOutput()
		if err == nil {
			outputStr := strings.TrimSpace(string(output))
			if outputStr == "active" {
				return nil
			}
		}

		time.Sleep(5 * time.Second)
	}

	return errors.New("timeout waiting for DnsmasqServer to be ready (iPXE binary and dnsmasq)")
}

func (c *VMClient) SSHKeyPath() string {
	return c.sshKeyPath
}

func (c *VMClient) DnsmasqIP() string {
	return c.dnsmasqIP
}

func (c *VMClient) StateDir() string {
	return c.stateDir
}

const vmXMLTemplate = `<domain type='kvm'>
  <name>{{ .Name }}</name>
  <uuid>{{ .UUID }}</uuid>
  <memory unit='MiB'>{{ .Memory }}</memory>
  <vcpu>{{ .VCPUs }}</vcpu>
  <sysinfo type='smbios'>
    <system>
      <entry name='uuid'>{{ .UUID }}</entry>
    </system>
  </sysinfo>
  <os>
    {{- if eq .Firmware "uefi" }}
    <type arch='x86_64' machine='q35'>hvm</type>
    <loader readonly='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE.fd</loader>
    {{- else }}
    <type arch='x86_64' machine='pc'>hvm</type>
    {{- end }}
    {{- range .BootOrder }}
    <boot dev='{{ . }}'/>
    {{- end }}
    <bios useserial='yes'/>
    <bootmenu enable='yes'/>
    <smbios mode='sysinfo'/>
  </os>
  <features>
    <acpi/>
    <apic/>
  </features>
  <cpu mode='host-passthrough'/>
  <clock offset='utc'/>
  <devices>
    <emulator>/usr/bin/qemu-system-x86_64</emulator>
{{- if .CDROMPath }}
    <disk type='file' device='cdrom'>
      <driver name='qemu' type='raw'/>
      <source file='{{ .CDROMPath }}'/>
      <target dev='hdc' bus='ide'/>
      <readonly/>
      <boot order='1'/>
    </disk>
{{- end }}
    <interface type='network'>
      <source network='{{ .Network }}'/>
{{- if .HasNetworkBoot }}
      <model type='e1000'/>
{{- else }}
      <model type='virtio'/>
{{- end }}
    </interface>
    <serial type='file'>
      <source path='{{ .ConsolePath }}' append='on'/>
      <target port='0'/>
    </serial>
    <console type='file'>
      <source path='{{ .ConsolePath }}' append='on'/>
      <target type='serial' port='0'/>
    </console>
    <graphics type='vnc' port='-1' autoport='yes'/>
  </devices>
</domain>`

func (c *VMClient) generateVMXML(name, consolePath string, spec VMSpec) (string, error) {
	tmpl, err := template.New("vm").Parse(vmXMLTemplate)
	if err != nil {
		return "", err
	}

	data := struct {
		VMSpec
		Name           string
		UUID           string
		HasNetworkBoot bool
		ConsolePath    string
	}{
		VMSpec:         spec,
		Name:           name,
		UUID:           uuid.NewString(),
		HasNetworkBoot: slices.Contains(spec.BootOrder, "network"),
		ConsolePath:    consolePath,
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}

	return buf.String(), nil
}
