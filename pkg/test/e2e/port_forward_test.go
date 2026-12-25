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
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func portForwardWithStandIn(t *testing.T, script string) *PortForward {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	pf := newPortForward("kubeconfig", "http", "localhost", port, ShaperAPIServicePort)
	pf.stderr = io.Discard
	return pf
}

func assertStopReturns(t *testing.T, pf *PortForward) {
	t.Helper()
	stopped := make(chan struct{})
	go func() {
		pf.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop() hangs, because a kubectl runs that nobody cancels")
	}
}

func TestAStoppedPortForwardStartsNoKubectl(t *testing.T) {
	pf := portForwardWithStandIn(t, "exec sleep 20")
	if err := pf.start(); err != nil {
		t.Fatal(err)
	}
	assertStopReturns(t, pf)
	last := pf.cmd

	if err := pf.startKubectl(); err == nil || pf.cmd != last {
		_ = pf.cmd.Process.Kill()
		t.Errorf("startKubectl() after Stop() = %v, want an error and no new process", err)
	}
}

func TestStopReturnsWhileKubectlStartsAgain(t *testing.T) {
	for attempt := range 300 {
		pf := portForwardWithStandIn(t, `mkdir "$0.started" 2>/dev/null && exit 1; exec sleep 20`)
		pf.shortestWait = time.Millisecond
		if err := pf.start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(attempt%60) * 100 * time.Microsecond)
		assertStopReturns(t, pf)
	}
}

func TestAPortForwardStartsKubectlAgainWhenItEnds(t *testing.T) {
	pf := portForwardWithStandIn(t, `mkdir "$0.started" 2>/dev/null && exit 1; touch "$0.again"; exec sleep 20`)
	pf.shortestWait = time.Millisecond
	standIn, err := exec.LookPath("kubectl")
	if err != nil {
		t.Fatal(err)
	}
	if err := pf.start(); err != nil {
		t.Fatal(err)
	}
	defer pf.Stop()

	started := standIn + ".again"
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			return
		}
	}
	t.Error("the port forward never started kubectl again")
}
