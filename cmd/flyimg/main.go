package main

import (
	"context"
	"flag"
	"log"
	"os"
	"time"

	"flyimg/internal/fsmflow"
	"flyimg/internal/store"
)

func main() {
	s3URL := flag.String("s3", "s3://flyio-platform-hiring-challenge/images", "S3 URL/prefix")
	dbPath := flag.String("db", "/var/lib/flyimg/state.db", "SQLite path")
	nodeID := flag.String("node-id", hostname(), "Unique worker id")
	key := flag.String("key", "", "Specific S3 key to process (optional)")
	verbose := flag.Bool("v", false, "verbose logging")
	dryRun := flag.Bool("dry-run", false, "list/select key only (no dmsetup/mount)")
	flag.Parse()

	if err := os.MkdirAll("/var/lib/flyimg", 0o755); err != nil { log.Fatal(err) }

	// long overall budget; per-step timeouts are set inside
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	db, err := store.Open(*dbPath)
	if err != nil { log.Fatal(err) }
	defer db.Close()

	flow := fsmflow.New(*s3URL, *nodeID, db)
	flow.Verbose = *verbose
	flow.DryRun  = *dryRun
	if *key != "" { flow.OverrideKey = *key }

	if err := flow.Run(ctx); err != nil {
		log.Fatalf("flow error: %v", err)
	}
}

func hostname() string { h, _ := os.Hostname(); if h == "" { h = "node" }; return h }
