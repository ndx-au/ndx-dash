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
	"time"

	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/web"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "web":
			if err := web.Run(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "admin":
			if err := runAdmin(context.Background(), os.Args[2:], os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "admin:", err)
				os.Exit(1)
			}
			return
		case "migrate":
			if err := runMigrate(os.Args[2:], os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "migrate:", err)
				os.Exit(1)
			}
			return
		case "pulse":
			os.Exit(runPulse(os.Args[2:], os.Stdout, os.Stderr))
		case "status", "peers", "why", "events", "tui":
			if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "inspect" {
		if err := inspect(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "inspect:", err)
			os.Exit(1)
		}
		return
	}
	demo := flag.Bool("demo", false, "start isolated practice mode")
	flag.Parse()
	switch {
	case *demo:
		fmt.Println(app.NewDemo().Current().Providers.Topology().Banner)
	case flag.Arg(0) == "version":
		fmt.Println("ndx-dash dev")
	default:
		flag.Usage()
	}
}

func inspect(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	b := fs.String("bundle", "", "public bundle-*.ndx")
	p := fs.String("pin", "", "independent pin.json")
	structured := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *b == "" || *p == "" || fs.NArg() != 0 {
		return errors.New("expected --bundle and --pin")
	}
	bundle, err := filepath.Abs(*b)
	if err != nil {
		return err
	}
	pin, err := filepath.Abs(*p)
	if err != nil {
		return err
	}
	o, err := ndxip.InspectBundle(bundle, pin, time.Now())
	if err != nil {
		return err
	}
	freshness := "Fresh"
	if o.Freshness == model.Stale {
		freshness = "Stale"
	}
	if *structured {
		return json.NewEncoder(out).Encode(struct {
			ndxip.Observation
			Source, Status, Signature string
		}{o, "SourceOffline", freshness, "Verified"})
	}
	fmt.Fprintf(out, "SourceOffline · generation %d · age %s · Verified · %s\n", o.Value.Generation, o.SnapshotAge, freshness)
	for _, p := range o.Value.Peers {
		fmt.Fprintln(out, "Peer", p.ID, p.SiteID)
	}
	for _, s := range o.Value.Services {
		fmt.Fprintln(out, "Service", s.Provider, s.Name, s.Port)
	}
	for _, e := range o.Value.Edges {
		fmt.Fprintln(out, "Grant", e.From, "->", e.To, e.Service, "revoked", e.Revoked)
	}
	for _, w := range o.Value.Warnings {
		fmt.Fprintln(out, "Warning", w)
	}
	return nil
}
