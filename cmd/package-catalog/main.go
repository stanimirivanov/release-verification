package main

import (
	"encoding/json/v2"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/stanimirivanov/release-verification/pilot"
)

func main() {
	dir := flag.String("evidence", "", "directory containing baseline.json and candidate.json")
	out := flag.String("out", ".", "existing output directory")
	flag.Parse()
	if *dir == "" {
		log.Fatal("-evidence is required")
	}
	var captures [2]pilot.Capture
	for i, name := range []string{"baseline.json", "candidate.json"} {
		data, err := os.ReadFile(filepath.Join(*dir, name))
		if err != nil {
			log.Fatal(err)
		}
		if err := json.Unmarshal(data, &captures[i]); err != nil {
			log.Fatal(err)
		}
	}
	data, err := pilot.PackageCatalog(captures[0], captures[1])
	if err != nil {
		log.Fatal(err)
	}
	path, err := pilot.WriteBundle(*out, data)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(path)
}
