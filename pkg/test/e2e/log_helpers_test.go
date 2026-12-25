//go:build e2e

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

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func logsOfPod(t *testing.T, lines ...string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "logs"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\ncat \"$(dirname \"$0\")/logs\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func tlsEntry(at time.Time, issuer string) string {
	return fmt.Sprintf(`{"time":%q,"level":"INFO","msg":"tls_client_connected","client_cn":"ipxe-client","client_issuer":%q}`,
		at.Format(time.RFC3339Nano), issuer)
}

func TestASearchDoesNotFindAnEntryFromBeforeItsStart(t *testing.T) {
	start := time.Now()
	logsOfPod(t, "no JSON", tlsEntry(start.Add(-500*time.Millisecond), "test"))

	if found, err := WaitForTLSClientConnected(t.Context(), "", "", "pod", "ipxe-client", start, time.Second); err == nil {
		t.Errorf("found %+v, although the entry is 0.5 seconds older than the start", found)
	}
}

func TestASearchFindsTheFirstEntryAfterItsStart(t *testing.T) {
	start := time.Now()
	logsOfPod(t, tlsEntry(start.Add(-time.Millisecond), "test"), tlsEntry(start.Add(time.Millisecond).UTC(), "machine"))

	found, err := WaitForTLSClientConnected(t.Context(), "", "", "pod", "ipxe-client", start, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if found.ClientIssuer != "machine" {
		t.Errorf("found the entry of the %s, want the entry of the machine", found.ClientIssuer)
	}
}
