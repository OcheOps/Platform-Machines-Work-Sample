package fsmflow

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"path/filepath"
	"time"

	"flyimg/internal/s3fetch"
	"flyimg/internal/store"
	"flyimg/internal/thinpool"
	"flyimg/internal/unpack"
)

type Flow struct {
	s3     *s3fetch.Client
	db     *store.DB
	nodeID string

	OverrideKey string
	Verbose     bool
	DryRun      bool
}

func New(s3url, nodeID string, db *store.DB) *Flow {
	return &Flow{
		s3:     s3fetch.MustNew(s3url),
		db:     db,
		nodeID: nodeID,
	}
}

func (f *Flow) logf(format string, args ...any) { if f.Verbose { log.Printf(format, args...) } }

func (f *Flow) Run(ctx context.Context) error {
	start := time.Now()
	f.s3.Verbose = f.Verbose
	f.logf("[start] node=%s", f.nodeID)
    // ... keep the rest of Run() as in your verbose version ...


	// Discover / pick a key
	var key string
	if f.OverrideKey != "" {
		key = f.OverrideKey
		f.logf("[discover] using provided key: %s", key)
	} else {
		f.logf("[discover] listing S3…")
		keys, err := f.s3.ListKeys(ctx)
		if err != nil { return err }
		if len(keys) == 0 { return errors.New("no keys") }
		key = keys[rand.IntN(len(keys))]
		f.logf("[discover] chose key: %s (from %d)", key, len(keys))
	}

	if f.DryRun {
		f.logf("[dry-run] selected key: %s (exiting before dmsetup)", key)
		return nil
	}

	// Claim
	f.logf("[claim] claiming %s…", key)
	claimed, err := f.db.TryClaim(ctx, key, f.nodeID)
	if err != nil { return err }
	if !claimed {
		f.logf("[claim] already claimed elsewhere; exiting")
		return nil
	}

	// Fetch
	f.logf("[fetch] downloading %s…", key)
	blobTmp, digest, size, err := f.s3.DownloadToTmp(ctx, key)
	if err != nil { return err }
	defer blobTmp.Cleanup()
	f.logf("[fetch] ok: digest=%s size=%d", digest, size)

	if err := f.db.IndexBlob(ctx, digest, key, size); err != nil {
		f.logf("[index] blob already indexed: %v", err)
	}

	// Thin-pool ensure
	f.logf("[thinpool] ensure pool exists…")
	if err := thinpool.EnsurePool(ctx); err != nil { return err }

	// Image thin
	imgDigest := digest
	f.logf("[image] ensure thin for image=%s", imgDigest)
	thinID, created, err := f.db.EnsureImage(ctx, imgDigest, digest)
	if err != nil { return err }
	dev := fmt.Sprintf("/dev/mapper/thin-%d", thinID)
	mountDir := filepath.Join("/var/lib/flyimg/mnt", fmt.Sprint(thinID))
	f.logf("[image] thinID=%d created=%v dev=%s", thinID, created, dev)

	if created {
		f.logf("[fs] mkfs.ext4 %s", dev)
		if err := thinpool.CreateThin(ctx, thinID); err != nil { return err }
		if err := thinpool.MkfsExt4(ctx, dev); err != nil { return err }

		f.logf("[fs] mount %s -> %s", dev, mountDir)
		if err := thinpool.Mount(ctx, dev, mountDir, false); err != nil { return err }
		defer thinpool.Umount(ctx, mountDir)

		f.logf("[unpack] extracting into %s", mountDir)
		if err := unpack.ExtractCanonical(blobTmp.Path, mountDir); err != nil { return err }

		if err := f.db.MarkImageReady(ctx, imgDigest); err != nil { return err }
		f.logf("[unpack] marked ready")
	}

	// Activate (snapshot)
	f.logf("[activate] snapshotting thinID=%d…", thinID)
	snapID, err := thinpool.Snapshot(ctx, thinID)
	if err != nil { return err }
	if err := f.db.RecordSnapshot(ctx, snapID, thinID); err != nil { return err }
	f.logf("[done] snapID=%d total=%s", snapID, time.Since(start).Round(time.Millisecond))
	return nil
}
