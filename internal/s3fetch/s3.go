package s3fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

type Client struct {
	bucket, prefix string
	hc      *http.Client
	Verbose bool // if true, print progress to stderr
}

func MustNew(s3url string) *Client {
	u := strings.TrimPrefix(s3url, "s3://")
	parts := strings.SplitN(u, "/", 2)
	bucket, prefix := parts[0], ""
	if len(parts) == 2 {
		prefix = parts[1]
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	return &Client{
		bucket: bucket,
		prefix: prefix,
		hc:     &http.Client{Transport: tr}, // no global timeout; we use per-request contexts
	}
}

func (c *Client) vhost(bucket string) string { return bucket + ".s3.amazonaws.com" }

// List using anonymous HTTPS (ListObjectsV2 XML). Per-call timeout: 2 min
func (c *Client) ListKeys(ctx context.Context) ([]string, error) {
	base := &url.URL{Scheme: "https", Host: c.vhost(c.bucket), Path: "/"}
	q := base.Query()
	q.Set("list-type", "2")
	if c.prefix != "" {
		q.Set("prefix", c.prefix)
	}
	base.RawQuery = q.Encode()

	var all []string
	var token string
	for {
		u := *base
		if token != "" {
			q := u.Query()
			q.Set("continuation-token", token)
			u.RawQuery = q.Encode()
		}

		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		req, _ := http.NewRequestWithContext(reqCtx, "GET", u.String(), nil)
		resp, err := c.hc.Do(req)
		if err != nil {
			cancel()
			return nil, err
		}
		if resp.StatusCode != 200 {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			cancel()
			return nil, fmt.Errorf("s3 list failed: HTTP %d", resp.StatusCode)
		}

		var lr listV2Result
		decErr := xml.NewDecoder(resp.Body).Decode(&lr)
		resp.Body.Close()
		cancel() // cancel AFTER we finish reading
		if decErr != nil {
			return nil, decErr
		}

		for _, it := range lr.Contents {
			if it.Key != "" {
				all = append(all, it.Key)
			}
		}
		if !lr.IsTruncated {
			break
		}
		token = lr.NextContinuationToken
		if token == "" {
			break
		}
	}
	if len(all) == 0 {
		return nil, errors.New("no keys found")
	}
	return all, nil
}

// headSize tries to fetch Content-Length; returns -1 if unknown
func (c *Client) headSize(ctx context.Context, key string) (int64, error) {
	u := url.URL{Scheme: "https", Host: c.vhost(c.bucket), Path: path.Join("/", key)}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(reqCtx, "HEAD", u.String(), nil)
	resp, err := c.hc.Do(req)
	if err != nil {
		return -1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return -1, fmt.Errorf("HEAD HTTP %d", resp.StatusCode)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		var n int64
		_, _ = fmt.Sscan(cl, &n)
		return n, nil
	}
	return -1, nil
}

// Download with retries; per-call timeout: 30 min (for big tars)
// Prints progress every ~32MB if Verbose.
func (c *Client) DownloadToTmp(ctx context.Context, key string) (TmpFile, string, int64, error) {
	// Try to learn size first (optional)
	size, _ := c.headSize(ctx, key)
	if c.Verbose {
		if size > 0 {
			fmt.Fprintf(os.Stderr, "[fetch] size: %d bytes (~%.2f MB)\n", size, float64(size)/1e6)
		} else {
			fmt.Fprintf(os.Stderr, "[fetch] size: unknown (no Content-Length)\n")
		}
	}

	u := url.URL{Scheme: "https", Host: c.vhost(c.bucket), Path: path.Join("/", key)}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		req, _ := http.NewRequestWithContext(reqCtx, "GET", u.String(), nil)
		resp, err := c.hc.Do(req)
		if err != nil {
			lastErr = err
		} else if resp.StatusCode == 200 {
			f, ferr := os.CreateTemp("", "blob-*")
			if ferr != nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				return TmpFile{}, "", 0, ferr
			}
			var wroteOK bool
			defer func() {
				if !wroteOK {
					os.Remove(f.Name())
				}
			}()

			h := sha256.New()
			var n int64
			buf := make([]byte, 1<<20) // 1MB
			nextReport := int64(32 << 20)

			start := time.Now()
			for {
				k, rerr := resp.Body.Read(buf)
				if k > 0 {
					if _, werr := f.Write(buf[:k]); werr != nil {
						lastErr = werr
						break
					}
					if _, herr := h.Write(buf[:k]); herr != nil {
						lastErr = herr
						break
					}
					n += int64(k)
					if c.Verbose && n >= nextReport {
						el := time.Since(start).Seconds()
						spd := float64(n) / (1024 * 1024) / el
						if size > 0 {
							pct := float64(n) * 100 / float64(size)
							fmt.Fprintf(os.Stderr, "[fetch] downloaded %.2f MB (%.1f%%) at %.2f MB/s\n", float64(n)/1e6, pct, spd)
						} else {
							fmt.Fprintf(os.Stderr, "[fetch] downloaded %.2f MB at %.2f MB/s\n", float64(n)/1e6, spd)
						}
						nextReport += int64(32 << 20)
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					lastErr = rerr
					break
				}
			}
			resp.Body.Close()
			if lastErr != nil {
				// backoff and retry
				time.Sleep(time.Duration(1<<attempt) * time.Second)
				continue
			}
			if serr := f.Sync(); serr != nil {
				lastErr = serr
				time.Sleep(time.Duration(1<<attempt) * time.Second)
				continue
			}
			if cerr := f.Close(); cerr != nil {
				lastErr = cerr
				time.Sleep(time.Duration(1<<attempt) * time.Second)
				continue
			}

			wroteOK = true
			digest := "sha256:" + hex.EncodeToString(h.Sum(nil))
			return TmpFile{Path: f.Name()}, digest, n, nil
		} else {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 404 {
				return TmpFile{}, "", 0, fmt.Errorf("s3 get %s: 404 not found", key)
			}
			lastErr = fmt.Errorf("s3 get HTTP %d", resp.StatusCode)
		}
		time.Sleep(time.Duration(1<<attempt) * time.Second) // 1s,2s,4s
	}
	return TmpFile{}, "", 0, fmt.Errorf("download failed: %v", lastErr)
}

type TmpFile struct{ Path string }
func (t TmpFile) Cleanup() { _ = os.Remove(t.Path) }

type listV2Result struct {
	XMLName               xml.Name  `xml:"ListBucketResult"`
	Name                  string    `xml:"Name"`
	IsTruncated           bool      `xml:"IsTruncated"`
	NextContinuationToken string    `xml:"NextContinuationToken"`
	Contents              []contents `xml:"Contents"`
}
type contents struct {
	Key          string `xml:"Key"`
	Size         int64  `xml:"Size"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
}
