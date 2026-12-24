package main

import (
	"flag"
	"fmt"
	"github.com/ndx-au/ndx-dash/internal/app"
)

func main() {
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
