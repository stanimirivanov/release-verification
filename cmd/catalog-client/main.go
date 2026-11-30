package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"time"

	"github.com/stanimirivanov/release-verification/pilot"
)

var variant = "storefront-original"

func main() {
	endpoint := flag.String("endpoint", "", "live catalog base URL")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := pilot.Collect(ctx, *endpoint, variant)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(output); err != nil {
		log.Fatal(err)
	}
}
