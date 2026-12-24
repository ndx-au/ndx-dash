package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/tui"
)

func run(ctx context.Context, args []string, out io.Writer) error {
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	demo := fs.Bool("demo", false, "isolated practice mode")
	var s console.Source
	fs.StringVar(&s.Bundle, "bundle", "", "public bundle-*.ndx")
	fs.StringVar(&s.Pin, "pin", "", "independent pin.json")
	var structured, follow, revoke, stale bool
	var count int
	var clustersFile string
	var opt tui.Options
	var query *m.Query
	if cmd != "tui" {
		fs.BoolVar(&structured, "json", false, "structured output")
	}
	switch cmd {
	case "why":
		query = new(m.Query)
		console.Bind(fs, query)
		fs.BoolVar(&revoke, "revoke-demo", false, "withdraw practice grant")
		fs.BoolVar(&stale, "stale-demo", false, "expire practice snapshot")
	case "events":
		fs.BoolVar(&follow, "follow", false, "follow through end of stream")
		fs.IntVar(&count, "count", 0, "maximum events")
	case "tui":
		fs.StringVar(&opt.Hermes, "hermes-profile", "", "absolute private Hermes review JSON profile")
		fs.StringVar(&opt.Profile, "sentinel-profile", "", "absolute private NDX Sentinel JSON profile")
		fs.StringVar(&clustersFile, "clusters", "", "optional absolute private JSON cluster list")
		fs.BoolVar(&opt.ASCII, "ascii", false, "ASCII only")
		fs.BoolVar(&opt.NoColor, "no-color", false, "disable styling")
		fs.StringVar(&opt.Prefs, "prefs", "", "private preferences directory")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if cmd == "events" {
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "count" && count == 0 {
				count = -1
			}
		})
	}
	if fs.NArg() != 0 || count < 0 {
		return errors.New("unexpected arguments or invalid count")
	}
	if query != nil {
		if err := console.Validate(fs, *query); err != nil {
			return err
		}
	}
	if clustersFile != "" {
		if *demo || s.Bundle != "" || s.Pin != "" || opt.Profile != "" || opt.Hermes != "" {
			return errors.New("select a single source")
		}
		list, err := app.LoadClustersFile(clustersFile)
		if err != nil {
			return err
		}
		opt.Clusters = list
	} else if opt.Profile != "" || opt.Hermes != "" {
		if *demo || s.Bundle != "" || s.Pin != "" {
			return errors.New("select a single source")
		}
	} else if *demo || cmd == "tui" && s.Bundle == "" && s.Pin == "" {
		if s.Bundle != "" || s.Pin != "" {
			return errors.New("demo cannot use bundle or pin")
		}
		s = console.Practice()
		if revoke {
			s.Demo.Revoke()
		}
		if stale {
			s.Demo.SetStale(true)
		}
	} else {
		if s.Bundle == "" || s.Pin == "" || revoke || stale {
			return errors.New("select --demo or --bundle FILE --pin FILE")
		}
		for _, p := range []*string{&s.Bundle, &s.Pin} {
			abs, err := filepath.Abs(*p)
			if err != nil {
				return err
			}
			*p = abs
		}
	}
	if cmd == "tui" {
		model, err := tui.New(s, opt)
		if err != nil {
			return err
		}
		_, err = tea.NewProgram(model, tea.WithAltScreen(), tea.WithContext(ctx), tea.WithOutput(out)).Run()
		return err
	}
	if cmd == "events" {
		return stream(ctx, out, s, structured, follow, count)
	}
	o, err := s.Read(query)
	if err != nil {
		return err
	}
	r := console.Status(o)

	var data any = r
	header := r.Source
	if o.Banner != "" {
		header = o.Banner
	}
	body := console.Overview(o) + "\n" + console.Radar(o)
	switch cmd {
	case "peers":
		data = struct {
			console.Report
			m.TopologySnapshot `json:"Topology"`
		}{r, o.Value}
		body = console.Peers(o.Value)
	case "why":
		a := o.Value.Admission
		data = struct {
			console.Report
			m.AdmissionExplain
		}{r, a}
		body = console.Why(a) + "\n" + console.Learn(console.Hint("mesh.why", a))
	}
	if structured {
		return json.NewEncoder(out).Encode(data)
	}
	_, err = fmt.Fprintln(out, header+"\n"+strings.Join(append(r.Warnings, body), "\n"))
	return err
}

// Demo has a finite script. A static archive has one snapshot event and EOF.
func stream(ctx context.Context, out io.Writer, s console.Source, structured, follow bool, count int) error {
	if count == 0 {
		count = 1
		if follow {
			count = 6
		}
	}
	enc := json.NewEncoder(out)
	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			return nil
		}
		topic := "snapshot"
		if i > 0 {
			if s.Demo == nil {
				break
			}
			switch i % 6 {
			case 1:
				s.Demo.Advance(time.Second)
				topic = "clock"
			case 2:
				s.Demo.Revoke()
				topic = "grant"
			case 3:
				s.Demo.SetStale(true)
				topic = "freshness"
			case 4:
				s.Demo.SetQuorum(false)
				topic = "quorum"
			default:
				s.Demo.Reset()
				topic = "reset"
			}
		}
		o, err := s.Read(nil)
		if err != nil {
			return err
		}
		e := events.Event{ID: uint64(i + 1), Provenance: o.Provenance, Banner: o.Banner, Topic: topic, Payload: o.Value.Admission.Verdict, Timestamp: o.ObservedAt}
		if structured {
			err = enc.Encode(e)
		} else {
			_, err = fmt.Fprintln(out, e.ID, console.Status(o).Source, e.Provenance.ProfileID, e.Provenance.InstanceID, e.Provenance.Generation, e.Topic, e.Payload, e.Banner)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
