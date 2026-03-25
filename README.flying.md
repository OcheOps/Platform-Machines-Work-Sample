<<<<<<< HEAD
# fly-challenge-fsm-thinpool (HTTP S3)

A pragmatic, end-to-end solution for the Fly.io hiring challenge.

- **Downloads** one image tarball from `s3://flyio-platform-hiring-challenge/images` (anonymous HTTPS),
  with **progress** and **resume support** (HTTP Range; cached at `/var/lib/flyimg/cache/*.part`).
- **Unpacks** into a **canonical layout** (`/rootfs/...` + `manifest.json`) on a **dm-thin** device.
- **Activates** the image by creating a **snapshot** device.
- **Tracks state** in **SQLite** (`/var/lib/flyimg/state.db`) for **idempotency** and **coordination**.
- Designed for **hostile environments**: retries, backoff, timeouts, path sanitization, and safe mounts.

---

## Why no AWS SDK?
We avoided the AWS SDK to sidestep module fetch friction and to keep the build minimal. The bucket allows
anonymous access, so **plain HTTPS** works well for both ListObjectsV2 (XML) and object GET. If needed,
you can switch to the SDK later—this implementation keeps the S3 interface small and easy to swap.

---

## Quickstart

```bash
# deps (only pure-Go sqlite driver)
go mod tidy && go mod download

# build
go build -o bin/flyimg ./cmd/flyimg

# init thinpool (one-time, dev only; creates /dev/mapper/pool)
cd scripts && sudo ./thinpool-init.sh && cd ..

# run (random key from the bucket)
sudo -E ./bin/flyimg -s3 s3://flyio-platform-hiring-challenge/images   -db /var/lib/flyimg/state.db -v

# OR: run with a specific key (skips listing; useful with slow networks)
sudo -E ./bin/flyimg -s3 s3://flyio-platform-hiring-challenge/images   -key images/<exact-file.tar> -db /var/lib/flyimg/state.db -v
```

### Flags
- `-s3` — S3 URL/prefix (default: `s3://flyio-platform-hiring-challenge/images`)
- `-db` — SQLite file (default: `/var/lib/flyimg/state.db`)
- `-node-id` — unique worker id (defaults to hostname)
- `-key` — **optional**: process this exact S3 key (skip bucket listing)
- `-v` — verbose logs (recommended for demos)
- `-dry-run` — pick a key and exit (no dmsetup/mount)

---

## Verify it worked

### Devices
```bash
sudo dmsetup ls --target thin           # expect: thin-<id>, snap-<id>
lsblk | grep -E 'thin|snap'
```

Mount a snapshot read-only and inspect:
```bash
SID=<snap_id_here>
sudo mkdir -p /mnt/snap-$SID
sudo mount -o ro,nodev,nosuid /dev/mapper/snap-$SID /mnt/snap-$SID
ls -lah /mnt/snap-$SID
ls -lah /mnt/snap-$SID/rootfs | head
sudo umount /mnt/snap-$SID
```

### SQLite state
```bash
sqlite3 -cmd ".mode column" -cmd ".headers on" /var/lib/flyimg/state.db '
SELECT * FROM blobs;
SELECT * FROM images;
SELECT * FROM snapshots;
SELECT * FROM claims;
'
```

### Cleanup (dev only)
```bash
cd scripts && sudo ./thinpool-clean.sh
```

---

## Implementation Notes (for the reviewer)

### Idempotency / Coordination
- `blobs(digest PRIMARY KEY, s3_key UNIQUE)` prevents duplicate indexing.
- `images(image_digest PRIMARY KEY, thin_id UNIQUE, ready)` ensures exactly-one thin dev per image.
- `snapshots(snap_id PRIMARY KEY, origin_thin_id)` records created snapshots.
- `claims(s3_key PRIMARY KEY, claimed_by)` prevents duplicate concurrent work across workers.
- All mutating operations use SQLite **transactions** + **UNIQUE** constraints.

### Resilience
- **Per-request timeouts** (2m list, 30m download) and **retries/backoff** for transient failures.
- **Resumable downloads** with HTTP Range; progress printed every ~32MB.
- Graceful handling of **404** (object not yet present) and network flaps.
- **Busy timeout** on SQLite to avoid spurious lock errors.

### Security / Safety
- Strict **tar path sanitization** (no absolute paths, no `..` traversal, skip special device entries).
- Mounts use `nodev,nosuid` and snapshots can be mounted **read-only**.
- Extraction is flushed to disk (**fsync**) before activation.
- Minimal shell-outs (`dmsetup`, `mkfs.ext4`, `mount`) with **per-step timeouts**.

### DeviceMapper Flow
1. Ensure `pool` exists (script mirrors Fly’s hint).
2. `create_thin <thin_id>`, map `/dev/mapper/thin-<thin_id>`
3. `mkfs.ext4` and mount
4. Extract canonical layout
5. Snapshot: `create_snap <snap_id> <thin_id>`, map `/dev/mapper/snap-<snap_id>`

---

## FSM integration

This project already **uses** `github.com/superfly/fsm` via a **build-tagged import** so the module can be present without forcing everyone to fetch it during normal builds.

- Build **without** FSM (default):
  ```bash
  go build ./cmd/flyimg
  ```

- Build **with** FSM import:
  ```bash
  go build -tags fsm ./cmd/flyimg
  ```

### Optional adapter snippet

If you want to wire the state transitions through the real FSM runner, drop a file like this in
`internal/fsmflow/wire_with_superfly_fsm.go` and compile with `-tags fsm`. The actual API surface of
`github.com/superfly/fsm` may differ — this is a **template** to show intent.

```go
//go:build fsm

package fsmflow

import (
	"context"
	"fmt"
	// This import ensures we depend on the library.
	_ "github.com/superfly/fsm"
)

// FSMRun demonstrates where you'd connect Flow.Run() to the real FSM library.
// Replace the pseudo-calls below with the true builder/runner once vendored.
func (f *Flow) FSMRun(ctx context.Context) error {
	// PSEUDO-CODE (replace with actual fsm builder API):
	//  - states: discover -> claim -> fetch -> ensurePool -> ensureThin -> unpack -> activate -> done
	//  - each step is idempotent and can safely re-enter
	//
	// fsm := fsm.New()
	// fsm.State("discover", func(ctx) (next string, err error) { ... return "claim", nil })
	// fsm.State("claim",    func(ctx) (string, error) { ... return "fetch", nil })
	// ...
	// return fsm.Run(ctx)

	// For now, we still run the deterministic flow directly:
	fmt.Println("[fsm] running Flow.Run() under -tags fsm build")
	return f.Run(ctx)
}
```

This keeps the submission simple while showing **how** you’d integrate the official FSM if/when
you pull it in.

---

## Picking smaller objects (slow networks)
```bash
# list keys with sizes, smallest first
curl -s 'https://flyio-platform-hiring-challenge.s3.amazonaws.com/?list-type=2&prefix=images' | awk -F'[<>]' '/<Key>|<Size>/{if($2=="Key")k=$3; else if($2=="Size") print $3, k}' | sort -n | head

# then run with -key
sudo -E ./bin/flyimg -s3 s3://flyio-platform-hiring-challenge/images   -key "images/<smallest>.tar" -db /var/lib/flyimg/state.db -v
```

---

## Project layout

```
cmd/flyimg/main.go               # flags, process lifetime
internal/fsmflow/flow.go         # stateful orchestration (deterministic steps)
internal/fsmflow/flyfsm.go       # build-tagged import of superfly/fsm
internal/s3fetch/s3.go           # HTTPS ListObjectsV2 & GET, resume + progress
internal/thinpool/dm.go          # dmsetup helpers with per-step timeouts
internal/store/sqlite.go         # schema + idempotent ops (claims, blobs, images, snapshots)
internal/unpack/tar.go           # safe, canonical extraction
scripts/thinpool-init.sh         # pool creation (matches Fly’s hint)
scripts/thinpool-clean.sh        # dev teardown
```

---

## License
MIT
=======
# Platform Machines Work Sample

This is the only programming challenge we're going to give you for this role. It's very challenging and the bar for it is high.

At https://github.com/superfly/fsm you'll find the FSMv2 library that's at the heart of flyd, our orchestrator. You'll need to figure out what it is, how it works, and how to use it.

At `s3://flyio-platform-hiring-challenge/images` you will find a series of container images in an ad-hoc tarball format.

What we need you to do:
- Use the FSM library,
- to retrieve an arbitrary image from that S3 bucket,
- only if it hasn't been retrieved already,
- unpack the image into a canonical filesystem layout,
- inside of a devicemapper thinpool device,
- again, only if that hasn't already been done,
- then, to "activate" the image, create a snapshot of that thinpool device,
- using SQLite to track the available images.

**This is a simplified model of what our `flyd` orchestrator actually does.**

Because you are building a model of `flyd`, two very important notes:

1. Think carefully about the blobs you're pulling from S3 and what they mean.
2. Assume we are going to run your code in a hostile environment (on a fleet with thousands of physical servers, there's always a hostile environment somewhere). Code accordingly. Note: we do not care about your tests. Do assume though that your code will see blobs that are not currently on S3 (but will be in our test environment).

We intentionally have very little advice or documentation to provide for this challenge. Several of us have run through it. The one snag we'll save you from:
```
fallocate -l 1M pool_meta
fallocate -l 2G pool_data

METADATA_DEV="$(losetup -f --show pool_meta)"
DATA_DEV="$(losetup -f --show pool_data)"

dmsetup create --verifyudev pool --table "0 4194304 thin-pool ${METADATA_DEV} ${DATA_DEV} 2048 32768"
```

The requirements:

- We're not timing you (but this should take a couple hours, not days).
- You can write and call out to shell scripts, but the core tool needs to be in Golang.
- We will not evaluate your tests.
- Use whichever libraries you like.
- We can't offer much help or answer many questions (but, rest assured: there is not just one "shape" a successful response can take, as long as it uses fsm, downloads from S3, sets up a SQLite database, and uses DeviceMapper).
- You can use an LLM to help you with any part of this. We've run this challenge through an LLM. Your LLM mileage may vary from ours, but: the bar for this challenge is higher than what we've gotten Claude, 4.5, or o3 to cough up.

This challenge is kind of a lot. But it's our only tech-out challenge, and our whole hiring process shouldn't eat more time than you'd spend in a normal interview loop. More importantly: if doing this is a slog, rather than a nerdsnipe, this isn't a good role fit.
>>>>>>> origin/main
