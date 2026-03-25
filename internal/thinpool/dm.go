package thinpool

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

func runWithTimeout(ctx context.Context, timeout time.Duration, name string, args ...string) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err := cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s timed out after %s", name, timeout)
	}
	return err
}

func EnsurePool(ctx context.Context) error {
	// quick check (5s)
	if err := runWithTimeout(ctx, 5*time.Second, "dmsetup", "info", "pool"); err == nil {
		return nil
	}
	return fmt.Errorf("thin-pool not found; run scripts/thinpool-init.sh first")
}

func CreateThin(ctx context.Context, id int) error {
	if err := runWithTimeout(ctx, 10*time.Second, "dmsetup", "message", "/dev/mapper/pool", "0", fmt.Sprintf("create_thin %d", id)); err != nil { return err }
	table := fmt.Sprintf("0 %d thin /dev/mapper/pool %d", 2097152, id)
	return runWithTimeout(ctx, 10*time.Second, "dmsetup", "create", fmt.Sprintf("thin-%d", id), "--table", table)
}

func Snapshot(ctx context.Context, originID int) (int, error) {
	snapID := int(time.Now().Unix() & 0xFFFFFF)
	if err := runWithTimeout(ctx, 10*time.Second, "dmsetup", "suspend", fmt.Sprintf("/dev/mapper/thin-%d", originID)); err != nil { return 0, err }
	if err := runWithTimeout(ctx, 10*time.Second, "dmsetup", "message", "/dev/mapper/pool", "0", fmt.Sprintf("create_snap %d %d", snapID, originID)); err != nil { return 0, err }
	if err := runWithTimeout(ctx, 10*time.Second, "dmsetup", "resume", fmt.Sprintf("/dev/mapper/thin-%d", originID)); err != nil { return 0, err }
	table := fmt.Sprintf("0 %d thin /dev/mapper/pool %d", 2097152, snapID)
	if err := runWithTimeout(ctx, 10*time.Second, "dmsetup", "create", fmt.Sprintf("snap-%d", snapID), "--table", table); err != nil { return 0, err }
	return snapID, nil
}

func MkfsExt4(ctx context.Context, dev string) error { return runWithTimeout(ctx, 60*time.Second, "mkfs.ext4", "-F", dev) }

func Mount(ctx context.Context, dev, dir string, ro bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { return err }
	var args []string
	if ro { args = append(args, "-o", "ro,nodev,nosuid") } else { args = append(args, "-o", "nodev,nosuid") }
	args = append(args, dev, dir)
	return runWithTimeout(ctx, 20*time.Second, "mount", args...)
}
func Umount(ctx context.Context, dir string) error { return runWithTimeout(ctx, 10*time.Second, "umount", dir) }
