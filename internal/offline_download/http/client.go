package http

import (
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/net"
	"github.com/OpenListTeam/OpenList/v4/internal/offline_download/tool"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
)

type SimpleHttp struct {
}

func (s SimpleHttp) Name() string {
	return "SimpleHttp"
}

func (s SimpleHttp) Items() []model.SettingItem {
	return []model.SettingItem{
		{Key: conf.SimpleHttpConcurrency, Value: "8", Type: conf.TypeNumber, Group: model.OFFLINE_DOWNLOAD, Flag: model.PRIVATE},
		{Key: conf.SimpleHttpPartSizeMB, Value: "4", Type: conf.TypeNumber, Group: model.OFFLINE_DOWNLOAD, Flag: model.PRIVATE},
	}
}

func (s SimpleHttp) Init() (string, error) {
	return "ok", nil
}

func (s SimpleHttp) IsReady() bool {
	return true
}

func (s SimpleHttp) AddURL(args *tool.AddUrlArgs) (string, error) {
	panic("should not be called")
}

func (s SimpleHttp) Remove(task *tool.DownloadTask) error {
	panic("should not be called")
}

func (s SimpleHttp) Status(task *tool.DownloadTask) (*tool.Status, error) {
	panic("should not be called")
}

func (s SimpleHttp) Run(task *tool.DownloadTask) error {
	streamPut := task.DeletePolicy == tool.UploadDownloadStream
	method := http.MethodGet
	if streamPut {
		method = http.MethodHead
	}
	req, err := http.NewRequestWithContext(task.Ctx(), method, task.Url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", base.UserAgent)
	if streamPut {
		req.Header.Set("Range", "bytes=0-")
	} else {
		// Probe with a 1-byte range: a 206 reply proves Range support and
		// gives the total size, so the body can be fetched multi-connection.
		// A 200 reply means Range is ignored and this body is the whole file.
		req.Header.Set("Range", "bytes=0-0")
	}
	resp, err := net.HttpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	emptyFile := !streamPut && resp.StatusCode == http.StatusRequestedRangeNotSatisfiable &&
		tool.ParseContentRangeTotal(resp.Header.Get("Content-Range")) == 0
	if resp.StatusCode >= 400 && !emptyFile {
		return fmt.Errorf("http status code %d", resp.StatusCode)
	}
	filename := ""
	if task.FileName != "" {
		filename, err = sanitizeFilename(task.FileName)
		if err != nil {
			filename = ""
		}
	}
	if filename == "" {
		filename, err = parseFilenameFromContentDisposition(resp.Header.Get("Content-Disposition"))
		if err != nil {
			filename, err = sanitizeFilename(resp.Request.URL.Path)
		}
		if err != nil {
			filename = strings.ReplaceAll(req.URL.Host, ":", "_")
			filename = fmt.Sprintf("%s-%d-%x", filename, time.Now().UnixMilli(), rand.Uint32())
		}
		// Links like PikPak /download?fid=... yield a bare "download" with
		// no extension; recover one from Content-Type so the file opens.
		if filepath.Ext(filename) == "" {
			if ct := resp.Header.Get("Content-Type"); ct != "" {
				if mt, _, err := mime.ParseMediaType(ct); err == nil && mt != "application/octet-stream" {
					if exts, err := mime.ExtensionsByType(mt); err == nil && len(exts) > 0 {
						filename += exts[0]
					}
				}
			}
		}
	}
	fileSize := resp.ContentLength
	if streamPut {
		if fileSize <= 0 {
			fileSize = tool.ParseContentRangeTotal(resp.Header.Get("Content-Range"))
		}
		task.SetTotalBytes(fileSize)
		task.TempDir = filename
		return nil
	}
	if emptyFile {
		fileSize = 0
	}
	// Decide the body source: multi-connection range download when the probe
	// proved Range support, otherwise this response body itself.
	var src io.Reader = resp.Body
	if resp.StatusCode == http.StatusPartialContent {
		if total := tool.ParseContentRangeTotal(resp.Header.Get("Content-Range")); total > 0 {
			fileSize = total
			resp.Body.Close()
			concurrency, partSize := tool.MultiDownloadParams()
			down := net.NewDownloader(func(d *net.Downloader) {
				d.Concurrency = concurrency
				d.PartSize = partSize
			})
			rc, err := down.Download(task.Ctx(), &net.HttpRequestParams{
				Range:     http_range.Range{Start: 0, Length: fileSize},
				Size:      fileSize,
				URL:       task.Url,
				HeaderRef: http.Header{"User-Agent": []string{base.UserAgent}},
			})
			if err != nil {
				return err
			}
			defer rc.Close()
			src = rc
			log.Infof("simple http download %s with %d connections, part size %d", filename, concurrency, partSize)
		} else {
			// 206 without a known total: fall back to a plain full GET.
			resp.Body.Close()
			req2, err := http.NewRequestWithContext(task.Ctx(), http.MethodGet, task.Url, nil)
			if err != nil {
				return err
			}
			req2.Header.Set("User-Agent", base.UserAgent)
			resp2, err := net.HttpClient().Do(req2)
			if err != nil {
				return err
			}
			defer resp2.Body.Close()
			if resp2.StatusCode >= 400 {
				return fmt.Errorf("http status code %d", resp2.StatusCode)
			}
			fileSize = resp2.ContentLength
			src = resp2.Body
		}
	}
	task.SetTotalBytes(fileSize)
	// save to temp dir
	if err := os.MkdirAll(task.TempDir, os.ModePerm); err != nil {
		return err
	}
	filePath := filepath.Join(task.TempDir, filename)
	cleanTempDir := filepath.Clean(task.TempDir) + string(filepath.Separator)
	if !strings.HasPrefix(filepath.Clean(filePath)+string(filepath.Separator), cleanTempDir) {
		return fmt.Errorf("filename illegal")
	}
	file, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer file.Close()
	if emptyFile {
		return nil
	}
	err = utils.CopyWithCtx(task.Ctx(), file, src, fileSize, task.SetProgress)
	return err
}

func init() {
	tool.Tools.Add(&SimpleHttp{})
}
