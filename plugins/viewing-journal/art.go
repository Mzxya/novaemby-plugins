package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const maxArtworkBytes = 8 << 20

func nearbyImage(itemPath, kind string) ([]byte, string) {
	if !filepath.IsAbs(itemPath) {
		return nil, ""
	}
	itemPath = filepath.Clean(itemPath)
	directory := filepath.Dir(itemPath)
	if directory == itemPath {
		return nil, ""
	}
	stat, err := os.Stat(itemPath)
	if err != nil {
		return nil, ""
	}
	names := []string{"poster", "folder", "cover"}
	if kind == "backdrop" {
		names = []string{"fanart", "backdrop"}
	}
	if stat.IsDir() {
		directory = itemPath
	} else {
		base := filepath.Base(itemPath)
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if kind == "backdrop" {
			names = append([]string{stem + "-fanart", stem + "-backdrop"}, names...)
		} else {
			names = append([]string{stem + "-poster", stem, stem + "-thumb"}, names...)
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, ""
	}
	defer root.Close()
	for _, name := range names {
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp"} {
			if data, mediaType := readImage(root, name+ext); data != nil {
				return data, mediaType
			}
		}
	}
	return nil, ""
}

func readImage(root *os.Root, name string) ([]byte, string) {
	stat, err := root.Lstat(name)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > maxArtworkBytes {
		return nil, ""
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxArtworkBytes+1))
	if err != nil || len(data) > maxArtworkBytes {
		return nil, ""
	}
	mediaType := http.DetectContentType(data)
	switch mediaType {
	case "image/jpeg", "image/png", "image/webp":
		return data, mediaType
	default:
		return nil, ""
	}
}

func (app *application) art(host *sdk.Host, r *sdk.Request) *sdk.Response {
	id, kind := r.Params["id"], strings.ToLower(r.Params["kind"])
	if kind == "primary" {
		kind = "poster"
	}
	if !validIdentifier(id) || kind != "poster" && kind != "backdrop" {
		return failure(http.StatusBadRequest, "无效的封面请求")
	}
	item, err := lookupItem(host, r, id)
	if err != nil || item == nil {
		return sdk.Status(http.StatusNoContent)
	}
	data, mediaType := nearbyImage(item.Path, kind)
	if data == nil && validIdentifier(item.SeriesID) && item.SeriesID != id {
		if series, err := lookupItem(host, r, item.SeriesID); err == nil && series != nil {
			data, mediaType = nearbyImage(series.Path, kind)
		}
	}
	if data == nil {
		return sdk.Status(http.StatusNoContent)
	}
	response := sdk.Bytes(http.StatusOK, mediaType, data)
	response.Header.Set("Cache-Control", "private, max-age=300")
	return response
}
