package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ndx-au/ndx-dash/internal/pulse"
)

func runPulse(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return runPulseContext(ctx, args, stdout, stderr)
}

func runPulseContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: ndx-dash pulse <publish|inbox|serve> [flags]")
		return 2
	}
	switch args[0] {
	case "publish":
		return runPulsePublish(ctx, args[1:], stdout, stderr)
	case "inbox":
		return runPulseInbox(args[1:], stdout, stderr)
	case "serve":
		return runPulseServe(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "pulse: unknown subcommand %q (expected publish, inbox, or serve)\n", args[0])
		return 2
	}
}

func runPulsePublish(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pulse publish", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profilePath := fs.String("profile", "", "path to private JSON pulse publisher profile")
	dryRun := fs.Bool("dry-run", false, "preview observations without publishing or advancing sequences")
	structured := fs.Bool("json", false, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*profilePath) == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: ndx-dash pulse publish --profile <path> [--dry-run] [--json]")
		return 2
	}

	absProfile, err := filepath.Abs(*profilePath)
	if err != nil {
		fmt.Fprintf(stderr, "pulse publish: %v\n", err)
		return 1
	}
	prof, err := pulse.LoadPublisherProfile(absProfile)
	if err != nil {
		fmt.Fprintf(stderr, "pulse publish: %v\n", err)
		return 1
	}
	pub, err := pulse.NewPublisher(prof)
	if err != nil {
		fmt.Fprintf(stderr, "pulse publish: %v\n", err)
		return 1
	}

	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if *dryRun {
		docs, err := pub.BuildObservations(callCtx)
		if err != nil {
			fmt.Fprintf(stderr, "pulse publish: %v\n", err)
			return 1
		}
		if *structured {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(map[string]any{
				"dry_run":      true,
				"observations": docs,
			}); err != nil {
				fmt.Fprintf(stderr, "pulse publish: %v\n", err)
				return 1
			}
			return 0
		}
		if len(docs) == 0 {
			fmt.Fprintln(stdout, "No opted-in Companion kits matched (dry-run — nothing sent).")
			return 0
		}
		for _, d := range docs {
			usageText := "unknown (omitted)"
			if d.Usage != nil {
				usageText = fmt.Sprintf("%d runs (%d ok, %d active days)", d.Usage.Runs, d.Usage.Successful, d.Usage.ActiveDays)
			}
			fmt.Fprintf(stdout, "[dry-run] publisher=%s kit=%s seq=%d rev=%s state=%s usage=%s quality=%s/%s deps=origins:%d,secrets:%d,stores:%d\n",
				d.PublisherID, d.KitID, d.Sequence, d.Kit.Revision, d.Kit.DevelopmentState,
				usageText, d.Quality.Validation, d.Quality.Tests,
				d.Dependencies.OriginCount, d.Dependencies.SecretRefCount, d.Dependencies.StoreCount)
		}
		return 0
	}

	results, err := pub.Publish(callCtx)
	if err != nil {
		fmt.Fprintf(stderr, "pulse publish: %v\n", err)
		return 1
	}
	if *structured {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{
			"dry_run": false,
			"results": results,
		}); err != nil {
			fmt.Fprintf(stderr, "pulse publish: %v\n", err)
			return 1
		}
		return 0
	}
	if len(results) == 0 {
		fmt.Fprintln(stdout, "No opted-in Companion kits published.")
		return 0
	}
	for _, r := range results {
		fmt.Fprintf(stdout, "published publisher=%s kit=%s seq=%d rev=%s status=%d\n",
			r.PublisherID, r.KitID, r.Sequence, r.Revision, r.StatusCode)
	}
	return 0
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

func runPulseInbox(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pulse inbox", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", "", "path to Corporate Ops-Base Git repository")
	publisherID := fs.String("publisher", "", "publisher ID to match")
	var kitIDs stringListFlag
	fs.Var(&kitIDs, "kit", "optional kit ID filter (repeatable or comma-separated)")
	structured := fs.Bool("json", false, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*repoDir) == "" || strings.TrimSpace(*publisherID) == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: ndx-dash pulse inbox --repo <path> --publisher <id> [--kit <id>] [--json]")
		return 2
	}

	absRepo, err := filepath.Abs(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "pulse inbox: %v\n", err)
		return 1
	}
	candidates, err := pulse.PollInbox(absRepo, *publisherID, kitIDs)
	if err != nil {
		fmt.Fprintf(stderr, "pulse inbox: %v\n", err)
		return 1
	}
	if *structured {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{
			"publisher_id": *publisherID,
			"nominations":  candidates,
		}); err != nil {
			fmt.Fprintf(stderr, "pulse inbox: %v\n", err)
			return 1
		}
		return 0
	}
	if len(candidates) == 0 {
		fmt.Fprintf(stdout, "No migration nominations for publisher %s.\n", *publisherID)
		return 0
	}
	for _, c := range candidates {
		fmt.Fprintf(stdout, "%s  kit=%s  rev=%s  stage=%s  target=%s  publisher=%s\n",
			c.ID, c.Kit, c.KitRevision, c.Stage, c.TargetServer, c.SourcePublisher)
		if c.Rationale != "" {
			fmt.Fprintf(stdout, "  rationale: %s\n", c.Rationale)
		}
	}
	return 0
}

func runPulseServe(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pulse serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listenAddr := fs.String("pulse-listen", "", "address for isolated Pulse Receiver (loopback or TLS-protected)")
	dataDir := fs.String("data-dir", "", "private 0700 directory for Pulse JSON snapshots")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file (required for non-loopback listen)")
	tlsKey := fs.String("tls-key", "", "TLS private key file (required for non-loopback listen)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*listenAddr) == "" || strings.TrimSpace(*dataDir) == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: ndx-dash pulse serve --pulse-listen <addr> --data-dir <dir> [--tls-cert <path> --tls-key <path>]")
		return 2
	}

	if err := pulse.ValidateListenAddr(*listenAddr, *tlsCert, *tlsKey, nil); err != nil {
		fmt.Fprintf(stderr, "pulse serve: %v\n", err)
		return 1
	}

	absDataDir, err := filepath.Abs(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "pulse serve: %v\n", err)
		return 1
	}
	store, err := pulse.OpenStore(pulse.StoreConfig{DataDir: absDataDir})
	if err != nil {
		fmt.Fprintf(stderr, "pulse serve: %v\n", err)
		return 1
	}
	defer store.Close()

	rec, err := pulse.NewReceiver(pulse.ReceiverConfig{
		ListenAddr:  *listenAddr,
		Store:       store,
		TLSCertFile: *tlsCert,
		TLSKeyFile:  *tlsKey,
	})
	if err != nil {
		fmt.Fprintf(stderr, "pulse serve: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "pulse receiver listening on %s (%s)\n", *listenAddr, pulse.KitObservationsRoute)
	if err := rec.Serve(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "pulse serve: %v\n", err)
		return 1
	}
	return 0
}
