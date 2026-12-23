package tool

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/net"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
)

// MultiDownloadParams returns the configured connection count and part size
// (bytes) for SimpleHttp downloads. Defaults: 8 connections, 4MB parts.
// A concurrency of 1 disables multi-connection download.
func MultiDownloadParams() (concurrency int, partSize int) {
	concurrency = setting.GetInt(conf.SimpleHttpConcurrency, 8)
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > 32 {
		concurrency = 32
	}
	partMB := setting.GetInt(conf.SimpleHttpPartSizeMB, 4)
	if partMB < 1 {
		partMB = 1
	}
	if partMB > 64 {
		partMB = 64
	}
	return concurrency, partMB * utils.MB
}

// ParseContentRangeTotal extracts the total size from a Content-Range header
// value such as "bytes 0-0/12345". Returns -1 when unknown ("bytes 0-0/*").
func ParseContentRangeTotal(contentRange string) int64 {
	_, total, ok := strings.Cut(contentRange, "/")
	if !ok {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// ProbeRangeSupport checks with a 1-byte Range request whether the server
// really answers 206 with the expected total size. Multi-connection download
// must only be enabled then; servers ignoring Range would otherwise return
// the whole file for every part and corrupt the result.
func ProbeRangeSupport(ctx context.Context, url string, size int64) bool {
	if size <= 0 {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", base.UserAgent)
	req.Header.Set("Range", "bytes=0-0")
	resp, err := net.HttpClient().Do(req)
	if err != nil {
		log.Debugf("range probe failed for %s: %v", url, err)
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusPartialContent {
		return false
	}
	return ParseContentRangeTotal(resp.Header.Get("Content-Range")) == size
}
