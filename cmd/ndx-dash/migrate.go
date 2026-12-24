package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/ndx-au/ndx-dash/internal/migrate"
)

func runMigrate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	from := fs.String("from-sentinel-dash", "", "path to exported legacy sentinel-dash JSON file or directory")
	to := fs.String("to", "", "destination private profiles directory")
	dryRun := fs.Bool("dry-run", false, "validate export without writing to destination")
	structured := fs.Bool("json", false, "emit JSON summary")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *from == "" || *to == "" {
		return errors.New("expected --from-sentinel-dash <file-or-dir> and --to <dir>")
	}
	absFrom, err := filepath.Abs(*from)
	if err != nil {
		return err
	}
	absTo, err := filepath.Abs(*to)
	if err != nil {
		return err
	}
	res, err := migrate.Migrate(migrate.Options{
		From:   absFrom,
		To:     absTo,
		DryRun: *dryRun,
	})
	if err != nil {
		return err
	}
	if *structured {
		return json.NewEncoder(out).Encode(res)
	}
	mode := "migrated"
	if res.DryRun {
		mode = "validated (dry-run)"
	}
	fmt.Fprintf(out, "NDX Dash migration %s: %d profile(s), %d cert pin(s)\n", mode, len(res.MigratedProfiles), len(res.MigratedPins))
	for _, p := range res.MigratedProfiles {
		keyDesc := "none"
		if p.KeyFingerprint != "" {
			keyDesc = p.KeypairID + " (" + p.KeyFingerprint[:12] + "...)"
		}
		fmt.Fprintf(out, "  profile %s [%s] %s · key=%s · bearer=%t · pins=%d\n",
			p.ID, p.Transport, p.Endpoint, keyDesc, p.HasBearerToken, p.CertPinCount)
	}
	return nil
}
