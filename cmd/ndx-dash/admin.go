package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ndx-au/ndx-dash/internal/admin"
)

func runAdmin(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: ndx-dash admin <publish|revoke|rollback> --admin-mode --admin-key FILE (--observer-spki HEX | --observer-key FILE) --endpoint URL [flags]")
	}
	sub := args[0]
	switch sub {
	case "publish", "revoke", "rollback":
	default:
		return fmt.Errorf("unknown admin subcommand %q (expected publish, revoke, or rollback)", sub)
	}

	fs := flag.NewFlagSet("admin "+sub, flag.ContinueOnError)
	adminMode := fs.Bool("admin-mode", false, "explicitly enable high-assurance admin mode")
	demo := fs.Bool("demo", false, "forbidden in admin mode")
	adminKey := fs.String("admin-key", "", "private 0600 admin credential JSON path")
	observerSPKI := fs.String("observer-spki", "", "read-only observer SPKI 64-char hex digest (must differ from admin SPKI)")
	observerKey := fs.String("observer-key", "", "optional private 0600 observer credential JSON path to derive/verify observer SPKI")
	endpoint := fs.String("endpoint", "", "directory admin endpoint (HTTPS or loopback HTTP)")
	structured := fs.Bool("json", false, "emit structured JSON")

	var (
		envelopePath      string
		clusterID         string
		currentGen        uint64
		targetID          string
		confirmDigest     string
		reason            string
		targetGen         uint64
		newGen            uint64
		currentStatePath  string
		rollbackStatePath string
	)
	switch sub {
	case "publish":
		fs.StringVar(&envelopePath, "envelope", "", "pre-authorized record envelope JSON file")
		fs.Uint64Var(&currentGen, "current-gen", 0, "current cluster generation")
	case "revoke":
		fs.StringVar(&clusterID, "cluster", "", "target cluster ID")
		fs.StringVar(&targetID, "target", "", "target device or grant ID to revoke")
		fs.Uint64Var(&currentGen, "current-gen", 0, "current cluster generation")
		fs.StringVar(&confirmDigest, "confirm", "", "explicit confirmation digest")
		fs.StringVar(&reason, "reason", "", "revocation reason")
	case "rollback":
		fs.Uint64Var(&targetGen, "target-gen", 0, "historical generation being rolled back to")
		fs.Uint64Var(&newGen, "new-gen", 0, "new strictly monotonic generation")
		fs.StringVar(&currentStatePath, "current-state", "", "current cluster state JSON file")
		fs.StringVar(&rollbackStatePath, "rollback-state", "", "rollback cluster state JSON file")
		fs.StringVar(&reason, "reason", "", "rollback reason")
	}

	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *demo {
		return admin.ErrDemoForbidden
	}
	if !*adminMode {
		return errors.New("admin operations require explicit --admin-mode")
	}
	if *adminKey == "" || (*observerSPKI == "" && *observerKey == "") || *endpoint == "" {
		return errors.New("required flags: --admin-mode --admin-key FILE (--observer-spki HEX | --observer-key FILE) --endpoint URL")
	}

	resolvedObserverSPKI := *observerSPKI
	if *observerKey != "" {
		absObs, err := filepath.Abs(*observerKey)
		if err != nil {
			return err
		}
		derived, err := admin.ObserverSPKIFromKey(absObs)
		if err != nil {
			return err
		}
		if resolvedObserverSPKI != "" {
			canon, err := admin.ValidateSPKIDigest(resolvedObserverSPKI)
			if err != nil {
				return err
			}
			if canon != derived {
				return admin.ErrInvalidObserverSPKI
			}
		}
		resolvedObserverSPKI = derived
	} else {
		var err error
		resolvedObserverSPKI, err = admin.ValidateSPKIDigest(resolvedObserverSPKI)
		if err != nil {
			return err
		}
	}

	absKey, err := filepath.Abs(*adminKey)
	if err != nil {
		return err
	}
	cred, err := admin.LoadCredential(absKey)
	if err != nil {
		return err
	}
	if err := admin.RequireAdmin(cred, resolvedObserverSPKI); err != nil {
		return err
	}

	client := &admin.Client{}
	var resp admin.AdminResponse
	switch sub {
	case "publish":
		if envelopePath == "" {
			return errors.New("publish requires --envelope FILE")
		}
		raw, err := os.ReadFile(envelopePath)
		if err != nil {
			return err
		}
		var env admin.RecordEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return err
		}
		resp, err = client.Publish(ctx, cred, resolvedObserverSPKI, admin.PublishRequest{
			Endpoint:          *endpoint,
			Envelope:          env,
			CurrentGeneration: currentGen,
		})
		if err != nil {
			return err
		}
	case "revoke":
		resp, err = client.Revoke(ctx, cred, resolvedObserverSPKI, admin.RevokeRequest{
			Endpoint:          *endpoint,
			ClusterID:         clusterID,
			TargetID:          targetID,
			CurrentGeneration: currentGen,
			ConfirmDigest:     confirmDigest,
			Reason:            reason,
		})
		if err != nil {
			return err
		}
	case "rollback":
		if currentStatePath == "" || rollbackStatePath == "" {
			return errors.New("rollback requires --current-state FILE and --rollback-state FILE")
		}
		curRaw, err := os.ReadFile(currentStatePath)
		if err != nil {
			return err
		}
		rbRaw, err := os.ReadFile(rollbackStatePath)
		if err != nil {
			return err
		}
		var curState, rbState admin.ClusterState
		if err := json.Unmarshal(curRaw, &curState); err != nil {
			return err
		}
		if err := json.Unmarshal(rbRaw, &rbState); err != nil {
			return err
		}
		resp, err = client.Rollback(ctx, cred, resolvedObserverSPKI, admin.RollbackRequest{
			Endpoint:      *endpoint,
			CurrentState:  curState,
			RollbackState: rbState,
			TargetGen:     targetGen,
			NewGeneration: newGen,
			Reason:        reason,
		})
		if err != nil {
			return err
		}
	}

	if !resp.OK && !resp.Accepted {
		return admin.ErrInvalidResponse
	}
	if *structured {
		return json.NewEncoder(out).Encode(resp)
	}
	status := "accepted"
	if resp.OK && !resp.Accepted {
		status = "ok"
	}
	if resp.Tombstone != nil {
		_, err = fmt.Fprintf(out, "admin %s %s · verified generation %d · tombstone %s (%s)\n", resp.Action, status, resp.Generation, resp.Tombstone.TombstoneID, resp.Tombstone.TargetID)
		return err
	}
	_, err = fmt.Fprintf(out, "admin %s %s · verified generation %d\n", resp.Action, status, resp.Generation)
	return err
}
