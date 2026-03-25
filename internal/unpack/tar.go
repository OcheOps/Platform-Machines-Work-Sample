package unpack

import (
    "archive/tar"
    "compress/gzip"
    "errors"
    "io"
    "os"
    "path/filepath"
    "strings"
)

func ExtractCanonical(tarPath, dst string) error {
    f, err := os.Open(tarPath); if err != nil { return err }
    defer f.Close()

    var r io.Reader = f
    if strings.HasSuffix(tarPath, ".gz") || strings.HasSuffix(tarPath, ".tgz") {
        zr, err := gzip.NewReader(f); if err != nil { return err }
        defer zr.Close()
        r = zr
    }
    tr := tar.NewReader(r)

    root := filepath.Join(dst, "rootfs")
    if err := os.MkdirAll(root, 0o755); err != nil { return err }

    for {
        hdr, err := tr.Next()
        if errors.Is(err, io.EOF) { break }
        if err != nil { return err }
        name := filepath.Clean(hdr.Name)
        if strings.HasPrefix(name, "/") || strings.Contains(name, "..") { continue }
        abs := filepath.Join(root, name)

        switch hdr.Typeflag {
        case tar.TypeDir:
            if err := os.MkdirAll(abs, 0o755); err != nil { return err }
        case tar.TypeReg, tar.TypeRegA:
            if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil { return err }
            out, err := os.OpenFile(abs, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
            if err != nil { return err }
            if _, err := io.Copy(out, tr); err != nil { out.Close(); return err }
            if err := out.Sync(); err != nil { out.Close(); return err }
            out.Close()
        default:
        }
    }
    return os.WriteFile(filepath.Join(dst, "manifest.json"), []byte(`{"schema":"canonical-v1"}`), 0o644)
}
