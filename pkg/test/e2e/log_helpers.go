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
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	ErrPodNotFound                = errors.New("pod not found")
	ErrPodLogsGet                 = errors.New("failed to get pod logs")
	ErrIPXERequestNotFound        = errors.New("iPXE request not found in logs")
	ErrTLSClientConnectedNotFound = errors.New("tls_client_connected log not found")
	ErrAssignmentSelectedNotFound = errors.New("assignment_selected log not found")
	ErrRolloutNotFinished         = errors.New("rollout of shaper-api not finished")
)

const (
	ShaperAPILabelSelector = "app.kubernetes.io/name=shaper-api"
	ShaperSystemNamespace  = "shaper-system"
)

type IPXERequestLog struct {
	ClientIP       string    `json:"client_ip"`
	UUID           string    `json:"uuid"`
	Buildarch      string    `json:"buildarch"`
	ProfileName    string    `json:"profile_name"`
	AssignmentName string    `json:"assignment_name"`
	Timestamp      time.Time `json:"time"`
	Message        string    `json:"msg"`
	Level          string    `json:"level"`
}

type profileMatchedLog struct {
	ProfileName   string `json:"profile_name"`
	AssignmentRef string `json:"assignment"`
	Message       string `json:"msg"`
}

type assignmentSelectedLog struct {
	AssignmentName string `json:"assignment_name"`
	Message        string `json:"msg"`
}

type TLSClientLog struct {
	ClientCN     string    `json:"client_cn"`
	ClientIssuer string    `json:"client_issuer"`
	ClientSerial string    `json:"client_serial"`
	Timestamp    time.Time `json:"time"`
	Message      string    `json:"msg"`
	Level        string    `json:"level"`
}

func WaitForShaperAPIRollout(ctx context.Context, c client.Client, kubeconfig string) error {
	output, err := exec.CommandContext(ctx, "kubectl", "--kubeconfig", kubeconfig,
		"rollout", "status", "deployment/shaper-api", "-n", ShaperSystemNamespace).CombinedOutput()
	if err != nil {
		return errors.Join(ErrRolloutNotFinished, fmt.Errorf("%s: %w", output, err))
	}

	for {
		_, ending, err := shaperAPIPods(ctx, c)
		if err == nil && len(ending) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(ErrRolloutNotFinished, fmt.Errorf("waiting for the end of %d old pods: %w", len(ending), ctx.Err()), err)
		case <-time.After(time.Second):
		}
	}
}

func shaperAPIPods(ctx context.Context, c client.Client) (staying, ending []corev1.Pod, err error) {
	pods := &corev1.PodList{}
	if err := c.List(ctx, pods,
		client.InNamespace(ShaperSystemNamespace),
		client.MatchingLabels{"app.kubernetes.io/name": "shaper-api"},
	); err != nil {
		return nil, nil, err
	}
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil {
			ending = append(ending, pod)
			continue
		}
		staying = append(staying, pod)
	}
	return staying, ending, nil
}

func GetShaperAPIPodName(ctx context.Context, c client.Client) (string, error) {
	pods, _, err := shaperAPIPods(ctx, c)
	if err != nil {
		return "", errors.Join(ErrPodNotFound, err)
	}

	for _, pod := range pods {
		if pod.Status.Phase == corev1.PodRunning {
			return pod.Name, nil
		}
	}

	if len(pods) > 0 {
		return pods[0].Name, nil
	}

	return "", errors.Join(ErrPodNotFound, errors.New("no shaper-api pods found"))
}

func GetPodLogs(ctx context.Context, kubeconfig, namespace, podName string, since time.Time) (string, error) {
	sinceSeconds := int(time.Since(since).Seconds()) + 1

	args := []string{
		"logs",
		podName,
		"-n", namespace,
		"--kubeconfig", kubeconfig,
	}

	if sinceSeconds > 0 && sinceSeconds < 86400 {
		args = append(args, "--since", (time.Duration(sinceSeconds) * time.Second).String())
	}

	cmd := exec.CommandContext(ctx, "kubectl", args...)
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", errors.Join(ErrPodLogsGet, errors.New(string(exitErr.Stderr)), err)
		}
		return "", errors.Join(ErrPodLogsGet, err)
	}

	return string(output), nil
}

func waitForLog[T any](
	ctx context.Context,
	kubeconfig, namespace, podName string,
	since time.Time,
	timeout time.Duration,
	find func(logs string) (*T, error),
) (*T, error) {
	deadline := time.Now().Add(timeout)

	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(err, lastErr)
		}

		logs, err := GetPodLogs(ctx, kubeconfig, namespace, podName, since)
		if err == nil {
			var found *T
			if found, err = find(entriesSince(logs, since)); err == nil {
				return found, nil
			}
		}
		lastErr = err

		time.Sleep(2 * time.Second)
	}

	return nil, fmt.Errorf("timeout after %v reading the logs of pod %s: %w", timeout, podName, lastErr)
}

func entriesSince(logs string, since time.Time) string {
	var entries strings.Builder
	for line := range strings.Lines(logs) {
		var entry struct {
			Time time.Time `json:"time"`
		}
		if json.Unmarshal([]byte(line), &entry) == nil && !entry.Time.Before(since) {
			entries.WriteString(line)
		}
	}
	return entries.String()
}

func FindIPXERequest(logs, clientIP string) (*IPXERequestLog, error) {
	return findIPXERequest(logs, "from client IP: "+clientIP, func(entry IPXERequestLog) bool {
		return entry.ClientIP == clientIP
	})
}

func FindIPXERequestWithUUID(logs, clientIP, vmUUID string) (*IPXERequestLog, error) {
	return findIPXERequest(logs, "from client IP: "+clientIP+" with UUID: "+vmUUID, func(entry IPXERequestLog) bool {
		return entry.ClientIP == clientIP && entry.UUID == vmUUID
	})
}

func FindIPXERequestByUUIDOnly(logs, vmUUID string) (*IPXERequestLog, error) {
	return findIPXERequest(logs, "with UUID: "+vmUUID, func(entry IPXERequestLog) bool {
		return strings.EqualFold(entry.UUID, vmUUID)
	})
}

func FindIPXERequestByBuildarch(logs, buildarch string) (*IPXERequestLog, error) {
	return findIPXERequest(logs, "with buildarch: "+buildarch, func(entry IPXERequestLog) bool {
		return entry.Buildarch == buildarch
	})
}

func findIPXERequest(logs, wanted string, matches func(IPXERequestLog) bool) (*IPXERequestLog, error) {
	for line := range strings.Lines(logs) {
		var entry IPXERequestLog
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Message == "ipxe_boot_request" && matches(entry) {
			return &entry, nil
		}
	}
	return nil, errors.Join(ErrIPXERequestNotFound, errors.New("no iPXE request found "+wanted))
}

func FindIPXERequestWithProfile(logs, clientIP string) (*IPXERequestLog, error) {
	lines := strings.Split(logs, "\n")

	var result *IPXERequestLog
	foundRequest := false
	var lastAssignment string
	var lastProfile string

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var rawEntry map[string]interface{}
		if err := json.Unmarshal([]byte(line), &rawEntry); err != nil {
			continue
		}

		msg, ok := rawEntry["msg"].(string)
		if !ok {
			continue
		}

		switch msg {
		case "ipxe_boot_request":
			var logEntry IPXERequestLog
			if err := json.Unmarshal([]byte(line), &logEntry); err != nil {
				continue
			}
			if logEntry.ClientIP == clientIP {
				result = &logEntry
				foundRequest = true
			}

		case "assignment_selected":
			if foundRequest && result.AssignmentName == "" {
				var asLog assignmentSelectedLog
				if err := json.Unmarshal([]byte(line), &asLog); err == nil {
					lastAssignment = asLog.AssignmentName
				}
			}

		case "profile_matched":
			if foundRequest && result.ProfileName == "" {
				var pmLog profileMatchedLog
				if err := json.Unmarshal([]byte(line), &pmLog); err == nil {
					lastProfile = pmLog.ProfileName
				}
			}
		}

		if foundRequest && lastAssignment != "" && lastProfile != "" {
			result.AssignmentName = lastAssignment
			result.ProfileName = lastProfile
			return result, nil
		}
	}

	if result != nil {
		if lastAssignment != "" {
			result.AssignmentName = lastAssignment
		}
		if lastProfile != "" {
			result.ProfileName = lastProfile
		}
		return result, nil
	}

	return nil, errors.Join(ErrIPXERequestNotFound,
		errors.New("no iPXE request found from client IP: "+clientIP))
}

func WaitForIPXERequest(
	ctx context.Context,
	kubeconfig, namespace, podName, clientIP string,
	since time.Time,
	timeout time.Duration,
) (*IPXERequestLog, error) {
	return waitForLog(ctx, kubeconfig, namespace, podName, since, timeout, func(logs string) (*IPXERequestLog, error) {
		return FindIPXERequest(logs, clientIP)
	})
}

func WaitForIPXERequestByUUID(
	ctx context.Context,
	kubeconfig, namespace, podName, vmUUID string,
	since time.Time,
	timeout time.Duration,
) (*IPXERequestLog, error) {
	return waitForLog(ctx, kubeconfig, namespace, podName, since, timeout, func(logs string) (*IPXERequestLog, error) {
		return FindIPXERequestByUUIDOnly(logs, vmUUID)
	})
}

func WaitForIPXERequestByBuildarch(
	ctx context.Context,
	kubeconfig, namespace, podName, buildarch string,
	since time.Time,
	timeout time.Duration,
) (*IPXERequestLog, error) {
	return waitForLog(ctx, kubeconfig, namespace, podName, since, timeout, func(logs string) (*IPXERequestLog, error) {
		return FindIPXERequestByBuildarch(logs, buildarch)
	})
}

type AssignmentSelectedLog struct {
	AssignmentName      string    `json:"assignment_name"`
	AssignmentNamespace string    `json:"assignment_namespace"`
	MatchedBy           string    `json:"matched_by"`
	Timestamp           time.Time `json:"time"`
	Message             string    `json:"msg"`
	Level               string    `json:"level"`
}

func FindAssignmentSelectedByUUID(logs, vmUUID string) (*AssignmentSelectedLog, error) {
	lines := strings.Split(logs, "\n")
	foundIPXERequest := false

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var rawEntry map[string]interface{}
		if err := json.Unmarshal([]byte(line), &rawEntry); err != nil {
			continue
		}

		msg, ok := rawEntry["msg"].(string)
		if !ok {
			continue
		}

		if msg == "ipxe_boot_request" {
			uuid, ok := rawEntry["uuid"].(string)
			if ok && strings.EqualFold(uuid, vmUUID) {
				foundIPXERequest = true
			}
			continue
		}

		if msg == "assignment_selected" && foundIPXERequest {
			var logEntry AssignmentSelectedLog
			if err := json.Unmarshal([]byte(line), &logEntry); err != nil {
				continue
			}
			return &logEntry, nil
		}
	}

	return nil, errors.Join(ErrAssignmentSelectedNotFound,
		errors.New("no assignment_selected log found for UUID: "+vmUUID))
}

func WaitForAssignmentSelectedByUUID(
	ctx context.Context,
	kubeconfig, namespace, podName, vmUUID string,
	since time.Time,
	timeout time.Duration,
) (*AssignmentSelectedLog, error) {
	return waitForLog(ctx, kubeconfig, namespace, podName, since, timeout, func(logs string) (*AssignmentSelectedLog, error) {
		return FindAssignmentSelectedByUUID(logs, vmUUID)
	})
}

func FindProfileMatchedLog(logs, profileName string) (*IPXERequestLog, error) {
	for line := range strings.Lines(logs) {
		var entry profileMatchedLog
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Message == "profile_matched" && entry.ProfileName == profileName {
			return &IPXERequestLog{
				ProfileName:    entry.ProfileName,
				AssignmentName: entry.AssignmentRef,
				Message:        entry.Message,
			}, nil
		}
	}

	return nil, errors.Join(ErrIPXERequestNotFound,
		errors.New("no profile_matched log found for profile: "+profileName))
}

func WaitForProfileMatched(
	ctx context.Context,
	kubeconfig, namespace, podName, profileName string,
	since time.Time,
	timeout time.Duration,
) (*IPXERequestLog, error) {
	return waitForLog(ctx, kubeconfig, namespace, podName, since, timeout, func(logs string) (*IPXERequestLog, error) {
		return FindProfileMatchedLog(logs, profileName)
	})
}

func FindTLSClientConnectedLog(logs, clientCN string) (*TLSClientLog, error) {
	for line := range strings.Lines(logs) {
		var entry TLSClientLog
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Message == "tls_client_connected" && entry.ClientCN == clientCN {
			return &entry, nil
		}
	}

	return nil, errors.Join(ErrTLSClientConnectedNotFound,
		errors.New("no tls_client_connected log found for client CN: "+clientCN))
}

func WaitForTLSClientConnected(
	ctx context.Context,
	kubeconfig, namespace, podName, clientCN string,
	since time.Time,
	timeout time.Duration,
) (*TLSClientLog, error) {
	return waitForLog(ctx, kubeconfig, namespace, podName, since, timeout, func(logs string) (*TLSClientLog, error) {
		return FindTLSClientConnectedLog(logs, clientCN)
	})
}
