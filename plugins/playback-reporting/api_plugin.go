package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

var hexColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// GET /playback-reporting
func (a *app) handlePage(_ *sdk.Host, _ *sdk.Request) *sdk.Response {
	b, err := fs.ReadFile(assetsFS, "assets/index.html")
	if err != nil {
		return sdk.Text(http.StatusInternalServerError, "无法加载插件页面")
	}
	resp := sdk.Bytes(http.StatusOK, "text/html; charset=utf-8", b)
	resp.Header.Set("Cache-Control", "no-store")
	return resp
}

// GET /playback-reporting/assets/*
func (a *app) handleAsset(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	rel := strings.TrimPrefix(r.Path, "/playback-reporting/assets/")
	clean := path.Clean("/" + rel)
	if strings.Contains(clean, "..") || clean == "/" {
		return sdk.Text(http.StatusNotFound, "Not found")
	}
	assetPath := "assets" + clean
	b, err := fs.ReadFile(assetsFS, assetPath)
	if err != nil {
		return sdk.Text(http.StatusNotFound, "Not found")
	}
	ct := mime.TypeByExtension(filepath.Ext(clean))
	if ct == "" {
		switch strings.ToLower(filepath.Ext(clean)) {
		case ".js":
			ct = "application/javascript; charset=utf-8"
		case ".css":
			ct = "text/css; charset=utf-8"
		default:
			ct = "application/octet-stream"
		}
	}
	resp := sdk.Bytes(http.StatusOK, ct, b)
	resp.Header.Set("Cache-Control", "public, max-age=3600")
	return resp
}

// GET /playback-reporting/api/settings
func (a *app) handleGetSettings(h *sdk.Host, r *sdk.Request) *sdk.Response {
	ui := a.repo.LoadUISettings(r.Context)
	// GET 响应绝不回传明文 Bot Token，仅返回配置状态与脱敏摘要
	rawTok := strings.TrimSpace(ui.RankNotify.TGBotToken)
	ui.RankNotify.TGBotToken = ""
	ui.RankNotify.TGBotTokenSet = rawTok != ""
	ui.RankNotify.TGBotTokenMasked = maskBotToken(rawTok)
	ui.RankNotify.ClearTGBotToken = false

	queries := a.repo.LoadSavedQueries(r.Context)
	totalRows, _ := a.repo.CountActivities(r.Context)

	var managedLibs []sdk.DynamicLibrary
	if h != nil {
		if libs, err := h.ListDynamicLibraries(r.Context); err == nil {
			managedLibs = libs
		}
	}
	if managedLibs == nil {
		managedLibs = []sdk.DynamicLibrary{}
	}

	return sdk.JSON(http.StatusOK, map[string]any{
		"ui": ui,
		"effective": map[string]any{
			"allowCustomSqlWrite":   h != nil && h.Config().Bool("allowCustomSqlWrite"),
			"maxDataAgeMonths":      a.effectiveRetentionMonths(h),
			"ignoreShorterThanSec":  a.effectiveIgnoreShorter(h),
			"maxBackupFiles":        a.effectiveMaxBackups(h),
			"backupOnRetentionTrim": a.effectiveBackupOnTrim(h),
		},
		"savedQueries":       queries,
		"managedDynamicLibs": managedLibs,
		"totalRecords":       totalRows,
		"timeZone":           a.zone.String(),
		"version":            a.version,
		"serverName":         a.serverName,
		"rankPaletteCount":   len(rankPalettes),
	})
}

// PUT /playback-reporting/api/settings
func (a *app) handleUpdateSettings(h *sdk.Host, r *sdk.Request) *sdk.Response {
	existing := a.repo.LoadUISettings(r.Context)
	var in PluginUISettings
	in.RankNotify = existing.RankNotify
	in.RankNotify.TGBotToken = ""
	if err := json.Unmarshal(r.Body, &in); err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "请求体格式不正确"})
	}
	// 处理独立 Bot Token：清空标记优先，否则留空沿用已有 Token
	if in.RankNotify.ClearTGBotToken {
		in.RankNotify.TGBotToken = ""
	} else if strings.TrimSpace(in.RankNotify.TGBotToken) == "" {
		in.RankNotify.TGBotToken = existing.RankNotify.TGBotToken
	}
	if apiRaw := strings.TrimSpace(in.RankNotify.TGAPIURL); apiRaw != "" {
		u, err := url.Parse(apiRaw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "Telegram API 地址必须以 http:// 或 https:// 开头"})
		}
	}
	in.RankNotify.normalize()
	// 校验配色
	cleanColors := make([]string, 0, len(in.ColourPalette))
	for _, c := range in.ColourPalette {
		c = strings.TrimSpace(c)
		if hexColorRe.MatchString(c) {
			cleanColors = append(cleanColors, strings.ToUpper(c))
		}
	}
	if len(cleanColors) > 0 {
		in.ColourPalette = cleanColors
	} else {
		in.ColourPalette = append([]string(nil), defaultColourPalette...)
	}
	// 校验热门动态库规则
	cleanRules := make([]DynamicLibRule, 0, len(in.DynamicLibRules))
	seenRule := map[string]bool{}
	for idx, rule := range in.DynamicLibRules {
		rule.Name = strings.TrimSpace(rule.Name)
		if rule.Name == "" {
			continue
		}
		extID := strings.TrimSpace(rule.ExternalID)
		if extID == "" {
			extID = fmt.Sprintf("hot-%d-%d", time.Now().Unix(), idx+1)
		}
		if seenRule[extID] {
			continue
		}
		seenRule[extID] = true
		switch strings.ToLower(strings.TrimSpace(rule.Type)) {
		case "movies", "movie":
			rule.Type = "movies"
		case "tvshows", "series", "tv", "episode":
			rule.Type = "tvshows"
		default:
			rule.Type = "mixed"
		}
		if rule.Days < 1 {
			rule.Days = 30
		}
		if rule.Days > 3650 {
			rule.Days = 3650
		}
		if rule.Size < 1 {
			rule.Size = 20
		}
		if rule.Size > 500 {
			rule.Size = 500
		}
		rule.ExternalID = extID
		cleanRules = append(cleanRules, rule)
	}
	in.DynamicLibRules = cleanRules
	if in.MaxDataAgeMonths < -1 {
		in.MaxDataAgeMonths = -1
	}
	if in.MaxDataAgeMonths > 120 {
		in.MaxDataAgeMonths = 120
	}
	if in.IgnoreShorterThanSec < 0 {
		in.IgnoreShorterThanSec = 0
	}
	if in.IgnoreShorterThanSec > 3600 {
		in.IgnoreShorterThanSec = 3600
	}
	if in.MaxBackupFiles < 1 {
		in.MaxBackupFiles = 10
	}
	if in.MaxBackupFiles > 100 {
		in.MaxBackupFiles = 100
	}

	if err := a.repo.SaveUISettings(r.Context, in); err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return a.handleGetSettings(h, r)
}

// DELETE /playback-reporting/api/activity/{rowid}
func (a *app) handleDeleteActivity(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	rowID, err := strconv.ParseInt(strings.TrimSpace(r.Params["rowid"]), 10, 64)
	if err != nil || rowID <= 0 {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "无效的记录 rowid"})
	}
	n, err := a.repo.DeleteActivityRow(r.Context, rowID)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]any{"deleted": n > 0, "rows": n})
}

// POST /playback-reporting/api/queries
func (a *app) handleSaveQuery(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	var in SavedQuery
	if err := json.Unmarshal(r.Body, &in); err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "请求体格式不正确"})
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Query = strings.TrimSpace(in.Query)
	if in.Name == "" || in.Query == "" {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "查询名称与 SQL 语句均不能为空"})
	}
	if in.ID == "" {
		in.ID = fmt.Sprintf("q-%d", time.Now().UnixNano())
	}
	list := a.repo.LoadSavedQueries(r.Context)
	updated := false
	for i := range list {
		if list[i].ID == in.ID || list[i].Name == in.Name {
			list[i] = in
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, in)
	}
	if err := a.repo.SaveQueries(r.Context, list); err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]any{"items": list, "saved": in})
}

// DELETE /playback-reporting/api/queries/{id}
func (a *app) handleDeleteQuery(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	id := strings.TrimSpace(r.Params["id"])
	list := a.repo.LoadSavedQueries(r.Context)
	next := make([]SavedQuery, 0, len(list))
	for _, q := range list {
		if q.ID != id {
			next = append(next, q)
		}
	}
	if err := a.repo.SaveQueries(r.Context, next); err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]any{"items": next})
}

// GET /playback-reporting/api/backups
func (a *app) handleListBackups(h *sdk.Host, _ *sdk.Request) *sdk.Response {
	dir := a.backupsDir(h)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return sdk.JSON(http.StatusOK, map[string]any{"items": []any{}})
	}
	type item struct {
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		ModTime int64  `json:"modTime"`
	}
	items := make([]item, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".tsv") {
			continue
		}
		if info, err := e.Info(); err == nil {
			items = append(items, item{Name: e.Name(), Size: info.Size(), ModTime: info.ModTime().Unix()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ModTime > items[j].ModTime })
	return sdk.JSON(http.StatusOK, map[string]any{"items": items})
}

// GET /playback-reporting/api/backups/{filename}
func (a *app) handleDownloadBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	name := strings.TrimSpace(r.Params["filename"])
	fullPath, err := a.safeBackupPath(h, name)
	if err != nil {
		return sdk.Text(http.StatusBadRequest, err.Error())
	}
	b, err := os.ReadFile(fullPath)
	if err != nil {
		return sdk.Text(http.StatusNotFound, "备份文件不存在")
	}
	resp := sdk.Bytes(http.StatusOK, "text/tab-separated-values; charset=utf-8", b)
	resp.Header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	return resp
}

// DELETE /playback-reporting/api/backups/{filename}
func (a *app) handleDeleteBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	name := strings.TrimSpace(r.Params["filename"])
	fullPath, err := a.safeBackupPath(h, name)
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	if err := os.Remove(fullPath); err != nil {
		return sdk.JSON(http.StatusNotFound, map[string]string{"error": "备份文件不存在"})
	}
	return sdk.JSON(http.StatusOK, map[string]bool{"deleted": true})
}

// POST /playback-reporting/api/import/jsonl（旧版 playback-history 迁移导入）
func (a *app) handleImportLegacyJSONL(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if len(r.Body) == 0 {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "上传内容为空"})
	}
	users, _ := a.users.ensure(r.Context, h)
	byName := map[string]string{}
	for _, u := range users {
		eid := normalizeUUIDKey(u.EmbyID)
		if eid == "" {
			eid = normalizeUUIDKey(u.ID)
		}
		if u.Name != "" && eid != "" {
			byName[strings.ToLower(strings.TrimSpace(u.Name))] = eid
		}
	}
	imported, skipped, err := a.repo.ImportLegacyJSONL(r.Context, string(r.Body), func(id, name string) string {
		if id != "" {
			if u, ok := a.users.lookup(r.Context, h, id); ok {
				if ek := normalizeUUIDKey(u.EmbyID); ek != "" {
					return ek
				}
				return normalizeUUIDKey(u.ID)
			}
		}
		if eid := byName[strings.ToLower(strings.TrimSpace(name))]; eid != "" {
			return eid
		}
		return normalizeUUIDKey(id)
	})
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": "导入失败: " + err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"imported": imported,
		"skipped":  skipped,
		"message":  fmt.Sprintf("已从旧版 history.jsonl 迁移 %d 条记录（跳过 %d 条重复/无效行）", imported, skipped),
	})
}

// POST /playback-reporting/api/dynamic-libs/sync
func (a *app) handleSyncDynamicLibs(h *sdk.Host, r *sdk.Request) *sdk.Response {
	msg, err := a.syncDynamicLibraries(r.Context, h, nil)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]string{"message": msg})
}

// DELETE /playback-reporting/api/dynamic-libs/{externalId}
func (a *app) handleDeleteDynamicLib(h *sdk.Host, r *sdk.Request) *sdk.Response {
	extID := strings.TrimSpace(r.Params["externalId"])
	if extID == "" {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "缺少 externalId"})
	}
	if h != nil {
		if err := h.DeleteDynamicLibrary(r.Context, extID); err != nil && err != sdk.ErrNotFound {
			return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
	}
	ui := a.repo.LoadUISettings(r.Context)
	next := make([]DynamicLibRule, 0, len(ui.DynamicLibRules))
	for _, rule := range ui.DynamicLibRules {
		if rule.ExternalID != extID {
			next = append(next, rule)
		}
	}
	ui.DynamicLibRules = next
	_ = a.repo.SaveUISettings(r.Context, ui)
	return sdk.JSON(http.StatusOK, map[string]bool{"deleted": true})
}

// POST /playback-reporting/api/notify/test
func (a *app) handleNotifyTest(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if h == nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": "宿主未就绪"})
	}
	total, _ := a.repo.CountActivities(r.Context)
	res, err := h.Notify(r.Context, sdk.NotifyRequest{
		Title:    "播放历史统计 · 测试通知",
		Body:     fmt.Sprintf("这是一条来自「播放历史统计」插件的测试通知。\n当前已记录播放历史：%d 条\n服务器时区：%s", total, a.zone.String()),
		Severity: "info",
		Tag:      "test",
	})
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	if !res.HasSubscriber {
		return sdk.JSON(http.StatusOK, map[string]any{
			"queued":        false,
			"hasSubscriber": false,
			"message":       "未检测到已开启「插件通知（plugin.notification）」的 Telegram 或 Webhook 订阅渠道，请先在 NovaEmby「通知」页面启用。",
		})
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"queued":        res.Queued,
		"hasSubscriber": true,
		"message":       "测试通知已成功加入 NovaEmby 通知发送队列。",
	})
}

func (a *app) mergeDraftRankNotify(ctx *sdk.Request, draft *RankNotifySettings) RankNotifySettings {
	saved := a.repo.LoadUISettings(ctx.Context).RankNotify
	if draft == nil {
		saved.normalize()
		return saved
	}
	cfg := *draft
	if cfg.ClearTGBotToken {
		cfg.TGBotToken = ""
	} else if strings.TrimSpace(cfg.TGBotToken) == "" {
		cfg.TGBotToken = saved.TGBotToken
	}
	cfg.normalize()
	return cfg
}

// POST /playback-reporting/api/rank-notify/preview
func (a *app) handleRankNotifyPreview(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		RankNotify   *RankNotifySettings `json:"rankNotify"`
		PaletteIndex *int                `json:"paletteIndex"`
		ExcludeIndex *int                `json:"excludeIndex"`
		AllowDemo    *bool               `json:"allowDemo"`
	}
	if len(r.Body) > 0 {
		_ = json.Unmarshal(r.Body, &req)
	}
	cfg := a.mergeDraftRankNotify(r, req.RankNotify)
	allowDemo := true
	if req.AllowDemo != nil {
		allowDemo = *req.AllowDemo
	}

	now := a.repo.now()
	board, err := a.buildLeaderboard(r.Context, h, cfg, now)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": "查询排行榜失败: " + err.Error()})
	}
	if board.TotalPlays == 0 && allowDemo {
		board = buildDemoLeaderboard(cfg, now)
	} else if board.TotalPlays > 0 {
		a.fetchBoardPosters(r.Context, h, board)
	}

	explicitIdx := -1
	if req.PaletteIndex != nil && *req.PaletteIndex >= 0 && *req.PaletteIndex < len(rankPalettes) {
		explicitIdx = *req.PaletteIndex
	} else if req.ExcludeIndex != nil && len(rankPalettes) > 1 {
		ex := *req.ExcludeIndex
		idx := cryptoRandInt(len(rankPalettes))
		if idx == ex {
			idx = (idx + 1 + cryptoRandInt(len(rankPalettes)-1)) % len(rankPalettes)
		}
		explicitIdx = idx
	}
	palIdx, pal := a.pickRankPalette(r.Context, explicitIdx, false)

	jpegBytes, err := a.renderBoardPoster(board, cfg, pal)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	htmlCaption, plainTitle, plainBody := buildRankCaptions(board, cfg)
	return sdk.JSON(http.StatusOK, map[string]any{
		"imageDataUrl": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBytes),
		"imageBytes":   len(jpegBytes),
		"paletteIndex": palIdx,
		"paletteName":  pal.Name,
		"paletteCount": len(rankPalettes),
		"captionHtml":  htmlCaption,
		"plainTitle":   plainTitle,
		"plainBody":    plainBody,
		"totalUsers":   board.TotalUsers,
		"totalPlays":   board.TotalPlays,
		"moviesCount":  len(board.Movies),
		"showsCount":   len(board.Shows),
		"periodLabel":  board.Period.PeriodLabel,
		"isDemo":       board.IsDemo,
	})
}

// POST /playback-reporting/api/rank-notify/test
func (a *app) handleRankNotifyTest(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var req struct {
		RankNotify   *RankNotifySettings `json:"rankNotify"`
		PaletteIndex *int                `json:"paletteIndex"`
		AllowDemo    *bool               `json:"allowDemo"`
	}
	if len(r.Body) > 0 {
		_ = json.Unmarshal(r.Body, &req)
	}
	cfg := a.mergeDraftRankNotify(r, req.RankNotify)
	palIdx := -1
	if req.PaletteIndex != nil && *req.PaletteIndex >= 0 && *req.PaletteIndex < len(rankPalettes) {
		palIdx = *req.PaletteIndex
	}
	allowDemo := true
	if req.AllowDemo != nil {
		allowDemo = *req.AllowDemo
	}

	msg, skipped, err := a.deliverRankNotify(r.Context, h, cfg, palIdx, false, allowDemo)
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	if skipped {
		return sdk.JSON(http.StatusOK, map[string]any{
			"ok":      false,
			"skipped": true,
			"message": msg,
		})
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"ok":      true,
		"message": msg,
	})
}

// GET /playback-reporting/api/played/stats（带分页与用户搜索，适合大用户场景）
func (a *app) handlePlayedStats(h *sdk.Host, r *sdk.Request) *sdk.Response {
	id := strings.TrimSpace(r.Query.Get("id"))
	if id == "" {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "缺少 id 参数"})
	}
	offset := parseIntQuery(r, "offset", 0)
	limit := parseIntQuery(r, "limit", 50)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	search := strings.TrimSpace(r.Query.Get("search"))
	res, err := h.ItemUserStats(r.Context, sdk.ItemUserStatsRequest{
		ItemID: id,
		Search: search,
		Offset: offset,
		Limit:  limit,
	})
	if err != nil {
		if err == sdk.ErrNotFound {
			return sdk.JSON(http.StatusNotFound, map[string]string{"error": "条目不存在"})
		}
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, res)
}
