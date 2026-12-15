package middleware

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	ginGzip "github.com/gin-contrib/gzip"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
)

var hashedFrontendAsset = regexp.MustCompile(`^/static/.+\.[0-9a-f]{8,}\.[a-z0-9]+$`)

// 同权重优先 Brotli，显式禁用的编码不能被通配符重新启用。
func frontendEncoding(accept string) string {
	weights := map[string]float64{}
	for part := range strings.SplitSeq(strings.ToLower(accept), ",") {
		name, params, _ := strings.Cut(part, ";")
		q := 1.0
		if params != "" {
			key, raw, _ := strings.Cut(strings.TrimSpace(params), "=")
			n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
			if strings.TrimSpace(key) != "q" || err != nil || !(n >= 0 && n <= 1) {
				continue
			}
			q = n
		}
		weights[strings.TrimSpace(name)] = q
	}
	best, encoding := weights["identity"], ""
	for _, name := range []string{"gzip", "br"} {
		q, ok := weights[name]
		if !ok {
			q = weights["*"]
		}
		if q > 0 && q >= best {
			best, encoding = q, name
		}
	}
	return encoding
}

type precompressedFile struct {
	once        sync.Once
	body        []byte
	contentType string
	err         error
}

// ServeFrontendFiles 按构建文件和编码复用压缩结果，随进程更新自动失效。
func ServeFrontendFiles(frontendFS static.ServeFileSystem) gin.HandlerFunc {
	fileServer := http.FileServer(frontendFS)
	var cache sync.Map
	return func(c *gin.Context) {
		urlPath := c.Request.URL.Path
		if !frontendFS.Exists("/", urlPath) {
			return
		}
		c.Abort()
		if hashedFrontendAsset.MatchString(urlPath) {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		}
		c.Writer.Header().Add("Vary", "Accept-Encoding")
		encoding := frontendEncoding(c.GetHeader("Accept-Encoding"))
		if encoding == "" || path.Clean(urlPath) != urlPath ||
			ginGzip.DefaultExcludedExtentions.Contains(path.Ext(urlPath)) ||
			strings.HasSuffix(urlPath, "/index.html") {
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}

		key := encoding + urlPath
		value, ok := cache.Load(key)
		if !ok {
			value, _ = cache.LoadOrStore(key, &precompressedFile{})
		}
		file := value.(*precompressedFile)
		file.once.Do(func() {
			f, err := frontendFS.Open(urlPath)
			if err != nil {
				file.err = err
				return
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				file.err = err
				return
			}
			if info.IsDir() {
				file.err = errors.New("directory")
				return
			}
			raw, err := io.ReadAll(f)
			if err != nil {
				file.err = err
				return
			}
			var compressed bytes.Buffer
			var writer io.WriteCloser
			if encoding == "br" {
				writer = brotli.NewWriterLevel(&compressed, 5)
			} else {
				writer = gzip.NewWriter(&compressed)
			}
			if _, err := writer.Write(raw); err != nil {
				file.err = err
				return
			}
			if err := writer.Close(); err != nil {
				file.err = err
				return
			}
			// Match http.FileServer: extension first, then content sniffing.
			file.contentType = mime.TypeByExtension(path.Ext(urlPath))
			if file.contentType == "" {
				file.contentType = http.DetectContentType(raw)
			}
			file.body = bytes.Clone(compressed.Bytes())
		})
		if file.err != nil {
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}

		// Range requests get the whole body; a server may ignore Range.
		header := c.Writer.Header()
		header.Set("Content-Encoding", encoding)
		header.Set("Content-Type", file.contentType)
		header.Set("Content-Length", strconv.Itoa(len(file.body)))
		c.Writer.WriteHeader(http.StatusOK)
		if c.Request.Method != http.MethodHead {
			_, _ = c.Writer.Write(file.body)
		}
	}
}
