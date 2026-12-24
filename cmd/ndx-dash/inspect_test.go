package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

func TestInspectCLI(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ndx-dash")
	if output, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	at := uint64(time.Now().Unix() - 2)
	n, err := enrollment.Init(at)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"laptop", "crm"} {
		if _, err = n.Enroll("default", wire.Token(name), at); err != nil {
			t.Fatal(err)
		}
	}
	if err = n.Grant("laptop", "crm", at); err != nil {
		t.Fatal(err)
	}
	p, err := json.Marshal(n.Pin)
	if err != nil {
		t.Fatal(err)
	}
	b, err := n.Build(at)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"pin.json": p, "bundle-cli.ndx": b, "state.json": []byte("{}")} {
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, extra ...string) (string, error) {
		cmd := exec.Command(bin, append([]string{"inspect", "--bundle", name, "--pin", "pin.json"}, extra...)...)
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	out, err := run("bundle-cli.ndx")
	if err != nil {
		t.Fatal(out, err)
	}
	for _, s := range []string{"SourceOffline", "generation 1", "age", "Verified", "Peer", "Service", "Grant"} {
		if !strings.Contains(out, s) {
			t.Fatal(out)
		}
	}
	out, err = run("bundle-cli.ndx", "--json")
	if err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, "SourceOffline") || !strings.Contains(out, "inventory") {
		t.Fatal(out, err)
	}
	out, err = run("state.json", "--json")
	if err == nil || !strings.Contains(out, "private state.json") {
		t.Fatal(out, err)
	}
	t.Log(strings.TrimSpace(out))
}
