package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const maxAvatarBytes = 2 << 20

func agentAvatarVersion(value any) string {
	var text string
	switch value := value.(type) {
	case json.Number:
		text = string(value)
	case string:
		text = value
	}
	if len(text) == 0 || len(text) > 20 {
		return ""
	}
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return ""
		}
	}
	version, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(version, 10)
}

func (app *application) agentAvatar(host *sdk.Host, request *sdk.Request) *sdk.Response {
	id := request.Params["id"]
	if !validIdentifier(id) {
		return failure(http.StatusBadRequest, "无效的头像请求")
	}
	run := app.state.Load()
	if host == nil || run == nil {
		return sdk.Status(http.StatusNoContent)
	}
	config, err := readNextEmbyConfig(host.Config())
	if err != nil || config.base == "" {
		return sdk.Status(http.StatusNoContent)
	}
	parent := request.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(run.context, cancel)
	defer stop()
	do := run.agentClient.Do
	if config.hasAdmin() {
		do = func(request *http.Request) (*http.Response, error) { return run.adminSession.do(request, config) }
	}
	return fetchAgentAvatar(ctx, do, config, id, agentAvatarVersion(request.Query.Get("t")))
}

func fetchAgentAvatar(ctx context.Context, do nextEmbyRequest, config nextEmbyConfig, id, version string) *sdk.Response {
	endpoint, err := url.JoinPath(config.base, "api/user/avatar", id)
	if err != nil {
		return sdk.Status(http.StatusNoContent)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return sdk.Status(http.StatusNoContent)
	}
	if version != "" {
		request.URL.RawQuery = url.Values{"t": {version}}.Encode()
	}
	request.Header.Set("Accept", "image/*")
	if !config.hasAdmin() {
		request.Header.Set("Authorization", "Bearer "+config.token)
	}
	upstream, err := do(request)
	if err != nil {
		return sdk.Status(http.StatusNoContent)
	}
	defer upstream.Body.Close()
	if upstream.StatusCode != http.StatusOK || upstream.ContentLength > maxAvatarBytes {
		return sdk.Status(http.StatusNoContent)
	}
	bytes, err := io.ReadAll(io.LimitReader(upstream.Body, maxAvatarBytes+1))
	if err != nil || len(bytes) > maxAvatarBytes {
		return sdk.Status(http.StatusNoContent)
	}
	switch mediaType := http.DetectContentType(bytes); mediaType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		result := sdk.Bytes(http.StatusOK, mediaType, bytes)
		result.Header.Set("Cache-Control", "private, max-age=300")
		return result
	default:
		return sdk.Status(http.StatusNoContent)
	}
}
