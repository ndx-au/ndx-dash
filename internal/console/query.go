package console

import (
	"errors"
	"flag"
	"io"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

func Bind(fs *flag.FlagSet, q *m.Query) {
	fs.StringVar(&q.From, "from", "", "source peer")
	fs.StringVar(&q.To, "to", "", "target peer")
	fs.StringVar(&q.Service, "service", "", "service name")
	fs.StringVar(&q.Action, "action", "", "service action")
	fs.IntVar(&q.Class, "class", 0, "consequence class (1-3)")
}

func Validate(fs *flag.FlagSet, q m.Query) error {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "class" {
			set = true
		}
	})
	if fs.NArg() != 0 || q.From == "" || q.To == "" || q.Service == "" || set && (q.Class < 1 || q.Class > 3) {
		return errors.New("use --from PEER --to PEER --service NAME [--action ACT] [--class 1-3]")
	}
	return nil
}

func Parse(args []string) (m.Query, error) {
	var q m.Query
	fs := flag.NewFlagSet("why", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	Bind(fs, &q)
	if len(args) >= 3 && len(args) <= 5 && args[0] != "" && args[0][0] != '-' {
		flagArgs := []string{"--from", args[0], "--to", args[1], "--service", args[2]}
		if len(args) >= 4 {
			flagArgs = append(flagArgs, "--action", args[3])
		}
		if len(args) == 5 {
			flagArgs = append(flagArgs, "--class", args[4])
		}
		args = flagArgs
	}
	if err := fs.Parse(args); err != nil {
		return q, err
	}
	return q, Validate(fs, q)
}
