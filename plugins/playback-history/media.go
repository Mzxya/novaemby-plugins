package main

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const (
	posterCacheMaxBytes = 16 << 20
	posterThumbMaxWidth = 240
	posterEntryMaxBytes = 2 << 20
)

type posterCacheEntry struct {
	key  string
	data []byte
	mime string
	etag string
}

type posterCache struct {
	mu    sync.Mutex
	order *list.List
	items map[string]*list.Element
	bytes int
}

func (c *posterCache) get(key string) (posterCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return posterCacheEntry{}, false
	}
	el, ok := c.items[key]
	if !ok {
		return posterCacheEntry{}, false
	}
	c.order.MoveToFront(el)
	return el.Value.(posterCacheEntry), true
}

func (c *posterCache) put(entry posterCacheEntry) {
	if len(entry.data) == 0 || len(entry.data) > posterEntryMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string]*list.Element)
		c.order = list.New()
	}
	if el, ok := c.items[entry.key]; ok {
		old := el.Value.(posterCacheEntry)
		c.bytes -= len(old.data)
		el.Value = entry
		c.bytes += len(entry.data)
		c.order.MoveToFront(el)
	} else {
		el := c.order.PushFront(entry)
		c.items[entry.key] = el
		c.bytes += len(entry.data)
	}
	for c.bytes > posterCacheMaxBytes && c.order.Len() > 0 {
		back := c.order.Back()
		old := back.Value.(posterCacheEntry)
		c.bytes -= len(old.data)
		delete(c.items, old.key)
		c.order.Remove(back)
	}
}

func downscalePoster(data []byte, mime string) ([]byte, string) {
	if mime != "image/jpeg" && mime != "image/png" {
		return data, mime
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= posterThumbMaxWidth || cfg.Width <= 0 || cfg.Height <= 0 {
		return data, mime
	}
	// Guard against decompression bombs on malformed files.
	if int64(cfg.Width)*int64(cfg.Height) > 40_000_000 {
		return data, mime
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, mime
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= posterThumbMaxWidth || sw <= 0 || sh <= 0 {
		return data, mime
	}
	dw := posterThumbMaxWidth
	dh := max(1, (sh*dw+sw/2)/sw)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// Pure-stdlib bilinear/box downscaler (keeps plugin repo stdlib-only).
	for y := 0; y < dh; y++ {
		sy0 := sb.Min.Y + y*sh/dh
		sy1 := sb.Min.Y + (y+1)*sh/dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > sb.Max.Y {
			sy1 = sb.Max.Y
		}
		for x := 0; x < dw; x++ {
			sx0 := sb.Min.X + x*sw/dw
			sx1 := sb.Min.X + (x+1)*sw/dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > sb.Max.X {
				sx1 = sb.Max.X
			}
			var sr, sg, sbSum, count uint64
			for py := sy0; py < sy1; py++ {
				for px := sx0; px < sx1; px++ {
					r, g, b, _ := src.At(px, py).RGBA()
					sr += uint64(r)
					sg += uint64(g)
					sbSum += uint64(b)
					count++
				}
			}
			if count == 0 {
				continue
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8((sr / count) >> 8),
				G: uint8((sg / count) >> 8),
				B: uint8((sbSum / count) >> 8),
				A: 255,
			})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}); err != nil {
		return data, mime
	}
	if out.Len() >= len(data) {
		return data, mime
	}
	return out.Bytes(), "image/jpeg"
}

func makeETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

func findArtworkFile(paths []string) (string, os.FileInfo, bool) {
	for _, path := range paths {
		stat, err := os.Lstat(path)
		if err != nil || !stat.Mode().IsRegular() || stat.Size() > 8<<20 {
			continue
		}
		return path, stat, true
	}
	return "", nil, false
}

func validatePosterTemplate(template string) error {
	if template == "" {
		return nil
	}
	if !strings.Contains(template, "{id}") {
		return errors.New("封面地址必须包含 {id}")
	}
	u, err := url.Parse(strings.ReplaceAll(template, "{id}", "1"))
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || strings.ContainsAny(template, "\\\r\n") {
		return errors.New("封面地址必须是同源绝对路径，不能包含域名")
	}
	for k := range u.Query() {
		lower := strings.ToLower(k)
		if lower == "api_key" || lower == "token" || lower == "access_token" {
			return errors.New("封面地址不能包含 Token 或 API 密钥")
		}
	}
	return nil
}
func requestContext(r *sdk.Request) context.Context {
	if r.Context != nil {
		return r.Context
	}
	return context.Background()
}

// Only sibling artwork of paths returned by official host.item is read.
// Neither request parameters nor records can supply a filesystem path.
func sidecarPaths(mediaPath string, directory bool) []string {
	if !filepath.IsAbs(mediaPath) || filepath.Clean(mediaPath) == string(filepath.Separator) {
		return nil
	}
	dir := mediaPath
	if !directory {
		dir = filepath.Dir(mediaPath)
	}
	names := []string{"poster.jpg", "poster.png", "poster.webp", "folder.jpg", "cover.jpg"}
	if !directory {
		base := strings.TrimSuffix(mediaPath, filepath.Ext(mediaPath))
		out := []string{base + "-poster.jpg", base + "-poster.png", base + ".jpg"}
		for _, n := range names {
			out = append(out, filepath.Join(dir, n))
		}
		return out
	}
	out := []string{}
	for _, n := range names {
		out = append(out, filepath.Join(dir, n))
	}
	return out
}
func readArtwork(paths []string) ([]byte, string, error) {
	for _, path := range paths {
		stat, err := os.Lstat(path)
		if err != nil || !stat.Mode().IsRegular() || stat.Size() > 8<<20 {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
		file.Close()
		if err != nil || len(data) > 8<<20 {
			continue
		}
		mime := http.DetectContentType(data)
		if mime == "image/jpeg" || mime == "image/png" || mime == "image/webp" {
			return data, mime, nil
		}
	}
	return nil, "", os.ErrNotExist
}
func posterResponse(r *sdk.Request, entry posterCacheEntry) *sdk.Response {
	if r != nil && r.Header != nil && entry.etag != "" && strings.TrimSpace(r.Header.Get("If-None-Match")) == entry.etag {
		resp := sdk.Status(http.StatusNotModified)
		resp.Header = http.Header{}
		resp.Header.Set("ETag", entry.etag)
		resp.Header.Set("Cache-Control", "private, max-age=300")
		return resp
	}
	resp := sdk.Bytes(200, entry.mime, entry.data)
	if entry.etag != "" {
		resp.Header.Set("ETag", entry.etag)
	}
	resp.Header.Set("Cache-Control", "private, max-age=300")
	resp.Header.Set("X-Content-Type-Options", "nosniff")
	return resp
}
func (a *application) poster(h *sdk.Host, r *sdk.Request) *sdk.Response {
	record, ok := a.store.Get(r.Params["id"])
	if !ok || record.ItemID == "" {
		return sdk.Text(404, "No artwork.")
	}
	ctx, cancel := context.WithTimeout(requestContext(r), 3*time.Second)
	defer cancel()
	ids := []string{record.ItemID}
	if record.SeriesID != "" && record.SeriesID != record.ItemID {
		ids = append([]string{record.SeriesID}, ids...)
	}
	for _, id := range ids {
		item, err := h.Item(ctx, id)
		if err != nil {
			continue
		}
		stat, err := os.Stat(item.Path)
		if err != nil {
			continue
		}
		paths := sidecarPaths(item.Path, stat.IsDir())
		if artPath, artStat, found := findArtworkFile(paths); found {
			cacheKey := fmt.Sprintf("%s|%d|%d", artPath, artStat.Size(), artStat.ModTime().UnixNano())
			if cached, hit := a.posters.get(cacheKey); hit {
				return posterResponse(r, cached)
			}
			data, mime, err := readArtwork([]string{artPath})
			if err == nil {
				thumb, thumbMime := downscalePoster(data, mime)
				entry := posterCacheEntry{
					key:  cacheKey,
					data: thumb,
					mime: thumbMime,
					etag: makeETag(thumb),
				}
				a.posters.put(entry)
				return posterResponse(r, entry)
			}
		}
		data, mime, err := readArtwork(paths)
		if err != nil {
			continue
		}
		thumb, thumbMime := downscalePoster(data, mime)
		return posterResponse(r, posterCacheEntry{
			data: thumb,
			mime: thumbMime,
			etag: makeETag(thumb),
		})
	}
	return sdk.Text(404, "No accessible sidecar artwork. Configure a verified same-origin image path if available.")
}
func (a *application) media(h *sdk.Host, r *sdk.Request) *sdk.Response {
	record, ok := a.store.Get(r.Params["id"])
	if !ok {
		return fail(404, "记录不存在")
	}
	result := map[string]any{"record": record.view(a.store.now()), "available": false}
	if record.ItemID != "" {
		ctx, cancel := context.WithTimeout(requestContext(r), 3*time.Second)
		defer cancel()
		item, err := h.Item(ctx, record.ItemID)
		if err == nil && item != nil && (item.ID != "" || item.Name != "") {
			// Intentionally omit the host filesystem path and provider credentials.
			result["available"] = true
			result["item"] = map[string]any{"id": item.ID, "name": item.Name, "originalTitle": item.OriginalTitle, "type": item.Type, "year": item.Year, "seriesName": item.SeriesName, "seasonNumber": item.SeasonNumber, "episodeNumber": item.EpisodeNumber, "runtimeTicks": item.RuntimeTicks, "providerIds": item.ProviderIDs}
		}
	}
	return sdk.JSON(200, result)
}
