package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

func TestDecodeKitsCompanionAndServerAndDeterministicSort(t *testing.T) {
	t.Run("companion-shape", func(t *testing.T) {
		raw := []byte(`{"ok":true,"kits":[
			{"namespace":"zeta","kit_name":"Customer Sync"},
			{"namespace":"acme","kit_name":"orders"},
			{"namespace":"acme","kit_name":"billing"}
		]}`)
		kits, err := DecodeKits(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(kits) != 3 {
			t.Fatalf("got %d kits, want 3", len(kits))
		}
		// Must sort deterministically by (namespace, kit_name, dir_name) with ZERO "Customer Sync" preference.
		want := []string{"acme.billing", "acme.orders", "zeta.Customer Sync"}
		for i, w := range want {
			if kits[i].FullName() != w || !kits[i].IsEnabled() || kits[i].On != nil {
				t.Fatalf("kit[%d] = %+v, want %s enabled with nil On", i, kits[i], w)
			}
		}
	})

	t.Run("server-shape-with-load-errors", func(t *testing.T) {
		raw := []byte(`{"ok":true,"kits":[
			{"namespace":"zeta","kit_name":"crm","name":"Customer Sync","description":"CRM sync","version":"2.1.0","public":false,"protected":true,"has_ui":true,"page_count":4,"form_count":2,"on":true},
			{"dir_name":"broken.kit_z","on":false,"load_error":"invalid kit.yaml"},
			{"namespace":"alpha","kit_name":"core","name":"Alpha Core","description":"Core","version":"1.0.0","public":true,"protected":false,"has_ui":false,"page_count":0,"form_count":0,"on":false},
			{"dir_name":"broken.kit_a","on":false,"load_error":"missing manifest"}
		]}`)
		kits, err := DecodeKits(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(kits) != 4 {
			t.Fatalf("got %d kits, want 4", len(kits))
		}
		// Load-error rows have empty namespace/kit_name so they sort first by dir_name, then alpha.core, then zeta.crm.
		if kits[0].DirName != "broken.kit_a" || kits[0].LoadError != "missing manifest" || kits[0].IsEnabled() {
			t.Fatalf("kit[0] = %+v", kits[0])
		}
		if kits[1].DirName != "broken.kit_z" || kits[1].LoadError != "invalid kit.yaml" || kits[1].IsEnabled() {
			t.Fatalf("kit[1] = %+v", kits[1])
		}
		if kits[2].FullName() != "alpha.core" || kits[2].On == nil || *kits[2].On || kits[2].IsEnabled() || !kits[2].Public {
			t.Fatalf("kit[2] = %+v", kits[2])
		}
		if kits[3].FullName() != "zeta.crm" || kits[3].Name != "Customer Sync" || kits[3].PageCount != 4 || kits[3].FormCount != 2 || !kits[3].HasUI || !kits[3].Protected || !kits[3].IsEnabled() {
			t.Fatalf("kit[3] = %+v", kits[3])
		}
	})

	t.Run("empty-healthy-kits", func(t *testing.T) {
		kits, err := DecodeKits([]byte(`{"ok":true,"kits":[]}`))
		if err != nil || kits == nil || len(kits) != 0 {
			t.Fatalf("expected non-nil empty slice, got %+v %v", kits, err)
		}
	})
}

func TestDecodeFlowsCompanionAndServerShapes(t *testing.T) {
	t.Run("companion-shape", func(t *testing.T) {
		raw := []byte(`{"ok":true,"flows":[
			{"id":"zeta-crm:sync","kit":"zeta.crm","name":"sync"},
			{"id":"acme-core:z_last","kit":"acme.core","name":"z_last"},
			{"id":"acme-core:a_first","kit":"acme.core","name":"a_first"}
		]}`)
		flows, err := DecodeFlows(raw)
		if err != nil {
			t.Fatal(err)
		}
		wantIDs := []string{"acme-core:a_first", "acme-core:z_last", "zeta-crm:sync"}
		if len(flows) != len(wantIDs) {
			t.Fatalf("got %d flows, want %d", len(flows), len(wantIDs))
		}
		for i, id := range wantIDs {
			if flows[i].ID != id {
				t.Fatalf("flow[%d].ID = %q, want %q", i, flows[i].ID, id)
			}
		}
	})

	t.Run("server-shape-without-ok-field", func(t *testing.T) {
		// Real Sentinel Server GET /fl returns FlowListResponse {"flows":[...]} without an "ok" field.
		raw := []byte(`{"flows":[
			{"id":"zeta-crm:sync","name":"sync","desc":"Sync CRM","ver":"1.2.0","params":{"dry_run":"bool"},"kit":"zeta.crm","src":"kit","triggers":["manual","schedule"],"stats":{"last_run":"2026-12-27T08:00:00Z","run_count":7}},
			{"id":"acme-core:health","name":"health","desc":"Health check","ver":"1.0.0","kit":"acme.core","src":"kit"}
		]}`)
		flows, err := DecodeFlows(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(flows) != 2 || flows[0].ID != "acme-core:health" || flows[1].ID != "zeta-crm:sync" {
			t.Fatalf("unexpected sorted flows: %+v", flows)
		}
		if flows[1].Desc != "Sync CRM" || flows[1].Ver != "1.2.0" || flows[1].Params["dry_run"] != "bool" || flows[1].Src != "kit" || len(flows[1].Triggers) != 2 || flows[1].Stats == nil || flows[1].Stats.RunCount != 7 || flows[1].Stats.LastRun == nil {
			t.Fatalf("missing server flow metadata: %+v", flows[1])
		}
	})

	t.Run("empty-healthy-flows", func(t *testing.T) {
		for _, payload := range []string{`{"ok":true,"flows":[]}`, `{"flows":[]}`} {
			flows, err := DecodeFlows([]byte(payload))
			if err != nil || flows == nil || len(flows) != 0 {
				t.Fatalf("expected non-nil empty slice for %s, got %+v %v", payload, flows, err)
			}
		}
	})
}

func TestCatalogClientAndKnownBadControls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-cat" {
			fmt.Fprint(w, `{"ok":false,"err":"AUTH.INVALID","msg":"bearer token required"}`)
			return
		}
		switch r.URL.Path {
		case "/hl/kt":
			fmt.Fprint(w, `{"ok":true,"kits":[{"namespace":"acme","kit_name":"demo"}]}`)
		case "/fl":
			fmt.Fprint(w, `{"ok":true,"flows":[{"id":"acme-demo:ping","kit":"acme.demo","name":"ping"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctrl, err := control.New(control.Config{Transport: control.TransportCompanionLocal, URL: srv.URL, Bearer: "tok-cat"})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := New(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	kits, err := cat.ListKits(context.Background())
	if err != nil || len(kits) != 1 || kits[0].FullName() != "acme.demo" {
		t.Fatalf("ListKits failed: %+v %v", kits, err)
	}
	flows, err := cat.ListFlows(context.Background())
	if err != nil || len(flows) != 1 || flows[0].ID != "acme-demo:ping" {
		t.Fatalf("ListFlows failed: %+v %v", flows, err)
	}

	// Unauthenticated HTTP 200 {ok:false} returns typed *control.APIError
	unauthCtrl, err := control.New(control.Config{Transport: control.TransportCompanionLocal, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	unauthCat, err := New(unauthCtrl)
	if err != nil {
		t.Fatal(err)
	}
	_, err = unauthCat.ListKits(context.Background())
	var apiErr *control.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 200 || apiErr.Code != "AUTH.INVALID" {
		t.Fatalf("expected AUTH.INVALID APIError, got %v", err)
	}

	// Known-bad payloads rejected
	for _, bad := range []string{`not json`, `{"ok":true,"kits":[]}{}`, `{"kits":[]}`, `{"ok":true,"kits":[{}]}`, `{"ok":true,"kits":null}`} {
		if _, err := DecodeKits([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeKits to reject %s", bad)
		}
	}
	for _, bad := range []string{`not json`, `{"flows":[]}{}`, `{"ok":true}`, `{"flows":[{}]}`, `{"flows":null}`} {
		if _, err := DecodeFlows([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeFlows to reject %s", bad)
		}
	}
	_, err = DecodeFlows([]byte(`{"ok":false,"err":"DENIED","code":"DENIED","msg":"DENIED"}`))
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.Code != "DENIED" {
		t.Fatalf("expected DENIED APIError from DecodeFlows, got %v", err)
	}
}
