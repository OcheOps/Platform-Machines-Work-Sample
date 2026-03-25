package store

import (
    "context"
    "database/sql"

    _ "modernc.org/sqlite"
)

type DB struct{ *sql.DB }

func Open(path string) (*DB, error) {
    db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
    if err != nil { return nil, err }
    stmts := []string{
        `CREATE TABLE IF NOT EXISTS blobs (digest TEXT PRIMARY KEY, s3_key TEXT UNIQUE, size_bytes INTEGER, created_at TEXT DEFAULT CURRENT_TIMESTAMP)`,
        `CREATE TABLE IF NOT EXISTS images (image_digest TEXT PRIMARY KEY, blob_digest TEXT NOT NULL, thin_id INTEGER UNIQUE, ext4_uuid TEXT, ready INTEGER NOT NULL DEFAULT 0, created_at TEXT DEFAULT CURRENT_TIMESTAMP)`,
        `CREATE TABLE IF NOT EXISTS snapshots (snap_id INTEGER PRIMARY KEY, origin_thin_id INTEGER NOT NULL, readonly INTEGER NOT NULL DEFAULT 1, created_at TEXT DEFAULT CURRENT_TIMESTAMP)`,
        `CREATE TABLE IF NOT EXISTS claims (s3_key TEXT PRIMARY KEY, claimed_by TEXT NOT NULL, claimed_at TEXT DEFAULT CURRENT_TIMESTAMP)`,
    }
    for _, s := range stmts { if _, err := db.Exec(s); err != nil { db.Close(); return nil, err } }
    return &DB{db}, nil
}

func (d *DB) TryClaim(ctx context.Context, key, by string) (bool, error) {
    _, err := d.ExecContext(ctx, `INSERT INTO claims(s3_key, claimed_by) VALUES (?, ?) ON CONFLICT DO NOTHING`, key, by)
    if err != nil { return false, err }
    var cnt int
    if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM claims WHERE s3_key = ? AND claimed_by = ?`, key, by).Scan(&cnt); err != nil { return false, err }
    return cnt == 1, nil
}

func (d *DB) IndexBlob(ctx context.Context, digest, key string, size int64) error {
    _, err := d.ExecContext(ctx, `INSERT INTO blobs(digest, s3_key, size_bytes) VALUES (?, ?, ?) ON CONFLICT(digest) DO NOTHING`, digest, key, size)
    return err
}

func (d *DB) EnsureImage(ctx context.Context, imgDigest, blobDigest string) (thinID int, created bool, err error) {
    tx, err := d.BeginTx(ctx, nil); if err != nil { return 0, false, err }
    defer func(){ if err != nil { tx.Rollback() } else { tx.Commit() } }()

    if err = tx.QueryRowContext(ctx, `SELECT thin_id FROM images WHERE image_digest = ?`, imgDigest).Scan(&thinID); err == nil {
        return thinID, false, nil
    }

    if err = tx.QueryRowContext(ctx, `SELECT IFNULL(MAX(COALESCE(thin_id,0)),0)+1 FROM images`).Scan(&thinID); err != nil { return 0, false, err }
    if _, err = tx.ExecContext(ctx, `INSERT INTO images(image_digest, blob_digest, thin_id, ready) VALUES (?, ?, ?, 0)`, imgDigest, blobDigest, thinID); err != nil { return 0, false, err }
    return thinID, true, nil
}

func (d *DB) MarkImageReady(ctx context.Context, imgDigest string) error {
    _, err := d.ExecContext(ctx, `UPDATE images SET ready = 1 WHERE image_digest = ?`, imgDigest)
    return err
}

func (d *DB) RecordSnapshot(ctx context.Context, snapID, originThin int) error {
    _, err := d.ExecContext(ctx, `INSERT INTO snapshots(snap_id, origin_thin_id, readonly) VALUES (?, ?, 1) ON CONFLICT DO NOTHING`, snapID, originThin)
    return err
}
