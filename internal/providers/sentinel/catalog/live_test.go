package catalog

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

const liveCompanionBinary = "/mnt/build/job.h67xSVPd/bin/snlitedev"

func TestLiveCompanionIntegration(t *testing.T) {
	if _, err := os.Stat(liveCompanionBinary); err != nil {
		t.Skipf("live companion binary %s not present: %v", liveCompanionBinary, err)
	}

	baseDir, err := os.MkdirTemp("", "snlive-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	if err := os.Chmod(baseDir, 0700); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(baseDir, "sre")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	sockDir := filepath.Join(baseDir, "sock")
	if err := os.Mkdir(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "c.sock")

	runSnlite := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(liveCompanionBinary, args...)
		cmd.Env = os.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("snlitedev %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runSnlite("-p", root, "sre", "init")
	runSnlite("-p", root, "sre", "kit", "new", "acme.demo")
	runSnlite("-p", root, "sre", "flow", "new", "--kit", "acme.demo", "ping")
	token := runSnlite("-p", root, "client", "add", "dash-e2e", "--harness", "ndx-dash")
	if token == "" {
		t.Fatal("expected non-empty client bearer token")
	}

	var stderr bytes.Buffer
	daemon := exec.Command(liveCompanionBinary, "-p", root, "harness", "start", "--socket", sockPath)
	daemon.Env = os.Environ()
	daemon.Stdout = &stderr
	daemon.Stderr = &stderr
	if err := daemon.Start(); err != nil {
		t.Fatalf("start snlitedev: %v", err)
	}
	t.Cleanup(func() {
		if daemon.Process != nil {
			_ = daemon.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- daemon.Wait() }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = daemon.Process.Kill()
				<-done
			}
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", sockPath, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snlitedev socket %s did not become ready: %v\nlogs:\n%s", sockPath, err, stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ctrl, err := control.New(control.Config{
		Transport: control.TransportCompanionLocal,
		Socket:    sockPath,
		Bearer:    token,
	})
	if err != nil {
		t.Fatal(err)
	}

	id, err := ctrl.Identity(ctx)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	if !id.OK || id.Edition != "companion" || id.Product != "companion" || id.Principal != "dash-e2e" || id.Harness != "ndx-dash" {
		t.Fatalf("unexpected live identity: %+v", id)
	}

	caps, err := ctrl.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities failed: %v", err)
	}
	if !caps.OK || caps.Edition != "companion" || caps.APIVersion != "2" || !caps.Has("execution.history.durable") || !caps.Has("transport.unix") || !caps.Has("proposal.durable") {
		t.Fatalf("unexpected live capabilities: %+v", caps)
	}

	live, err := ctrl.HealthLive(ctx)
	if err != nil || !live.OK {
		t.Fatalf("HealthLive failed: %+v %v", live, err)
	}
	ready, err := ctrl.HealthReady(ctx)
	if err != nil || !ready.OK {
		t.Fatalf("HealthReady failed: %+v %v", ready, err)
	}

	diag, err := ctrl.Diagnostics(ctx)
	if err != nil || !diag.OK || !diag.Ledger {
		t.Fatalf("Diagnostics failed: %+v %v", diag, err)
	}

	execPage, err := ctrl.ListExecutions(ctx, 20, 0, false)
	if err != nil || !execPage.OK || execPage.Executions == nil || len(execPage.Executions) != 0 {
		t.Fatalf("ListExecutions failed: %+v %v", execPage, err)
	}

	proposals, err := ctrl.ListProposals(ctx, 20)
	if err != nil || proposals == nil || len(proposals) != 0 {
		t.Fatalf("ListProposals failed: %+v %v", proposals, err)
	}

	_, err = ctrl.GetExecution(ctx, "does-not-exist")
	var apiErr *control.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 200 || apiErr.Code != "NOT_FOUND" {
		t.Fatalf("expected NOT_FOUND APIError for missing execution, got %v", err)
	}

	cat, err := New(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	kits, err := cat.ListKits(ctx)
	if err != nil {
		t.Fatalf("ListKits failed: %v", err)
	}
	if len(kits) != 1 || kits[0].Namespace != "acme" || kits[0].KitName != "demo" || !kits[0].IsEnabled() {
		t.Fatalf("unexpected live kits: %+v", kits)
	}

	flows, err := cat.ListFlows(ctx)
	if err != nil {
		t.Fatalf("ListFlows failed: %v", err)
	}
	if len(flows) != 1 || flows[0].ID != "acme-demo:ping" || flows[0].Kit != "acme.demo" || flows[0].Name != "ping" {
		t.Fatalf("unexpected live flows: %+v", flows)
	}

	// Verify unauthenticated request against live Companion yields typed AUTH.INVALID APIError.
	noAuthCtrl, err := control.New(control.Config{
		Transport: control.TransportCompanionLocal,
		Socket:    sockPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = noAuthCtrl.Identity(ctx)
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.Code != "AUTH.INVALID" {
		t.Fatalf("expected AUTH.INVALID APIError for unauthenticated call, got %v", err)
	}
}
