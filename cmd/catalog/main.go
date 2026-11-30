package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"

	"github.com/stanimirivanov/release-verification/pilot"
)

// Set at build time so the two providers are individually identifiable.
var variant = "baseline"

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP listen address")
	flag.Parse()
	if variant != "baseline" && variant != "candidate" {
		log.Fatal("unknown provider variant: ", variant)
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("http://" + l.Addr().String())
	log.Fatal(http.Serve(l, pilot.Catalog(variant)))
}
