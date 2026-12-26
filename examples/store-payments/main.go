// Command store-payments creates disposable synthetic purchase snapshots and replays local deliveries.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"stuntapi.com/stunt/examples/store-payments/fixtures"
)

func main() {
	out := flag.String("out", "", "new directory for disposable store fixtures")
	owner := flag.String("account", "00000000-0000-4000-8000-000000000001", "synthetic account UUID")
	file := flag.String("replay", "", "generated notification file")
	target := flag.String("to", "", "loopback HTTP receiver URL")
	queue := flag.String("queue", "", "loopback Stunt delivery control URL")
	bearer := flag.String("push-token", "", "path to generated push.jwt for Play")
	flag.Parse()
	if *queue != "" {
		if err := drain(*queue, *target, *bearer); err != nil {
			fail(err)
		}
		return
	}
	if *file != "" || *target != "" {
		if err := replay(*file, *target); err != nil {
			fail(err)
		}
		return
	}
	if *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := os.Mkdir(*out, 0700); err != nil {
		fail(err)
	}
	if err := fixtures.Generate(*out, *owner, time.Now()); err != nil {
		fail(err)
	}
}

func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
