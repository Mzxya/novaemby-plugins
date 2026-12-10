package main

import (
	"bytes"
	"context"
	"embed"
	"html"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const routeRoot = "/viewing-journal"

//go:embed assets/*
var assets embed.FS

func (app *application) routes() map[string]sdk.HandlerFunc {
	routes := map[string]sdk.HandlerFunc{
		"GET " + routeRoot:                             servePage,
		"GET " + routeRoot + "/":                       servePage,
		"GET " + routeRoot + "/overview":               app.overview,
		"GET " + routeRoot + "/update-check":           app.updateCheck,
		"GET " + routeRoot + "/active":                 app.active,
		"GET " + routeRoot + "/records":                app.records,
		"GET " + routeRoot + "/records/{id}/traffic":   app.recordTraffic,
		"GET " + routeRoot + "/media/{id}":             app.media,
		"GET " + routeRoot + "/art/{id}/{kind}":        app.art,
		"GET " + routeRoot + "/nextemby":               serveAgentPage,
		"GET " + routeRoot + "/agent-avatar/{id}":      app.agentAvatar,
		"GET " + routeRoot + "/agent-api/{operation}":  app.agentAPI,
		"POST " + routeRoot + "/agent-api/{operation}": app.agentAPI,
	}
	for name, mediaType := range map[string]string{
		"app.js": "text/javascript; charset=utf-8", "theme.js": "text/javascript; charset=utf-8",
		"styles.css": "text/css; charset=utf-8", "agent.js": "text/javascript; charset=utf-8",
		"agent.css": "text/css; charset=utf-8", "identity.js": "text/javascript; charset=utf-8",
		"plugin-version.js": "text/javascript; charset=utf-8",
	} {
		routes["GET "+routeRoot+"/"+name] = func(_ *sdk.Host, _ *sdk.Request) *sdk.Response {
			content, err := assets.ReadFile("assets/" + name)
			if err != nil {
				return failure(http.StatusNotFound, "找不到观影簿界面资源")
			}
			return sdk.Bytes(http.StatusOK, mediaType, content)
		}
	}
	for path, handle := range routes {
		routes[path] = requireAdmin(handle)
	}
	return routes
}

func requireAdmin(handler sdk.HandlerFunc) sdk.HandlerFunc {
	return func(host *sdk.Host, request *sdk.Request) *sdk.Response {
		var response *sdk.Response
		switch {
		case request.User == nil:
			response = failure(http.StatusUnauthorized, "请登录 NovaEmby")
		case !request.User.IsAdmin:
			response = failure(http.StatusForbidden, "仅管理员可查看观影簿")
		default:
			response = handler(host, request)
		}
		if response.Header == nil {
			response.Header = make(http.Header)
		}
		if response.Header.Get("Cache-Control") == "" {
			response.Header.Set("Cache-Control", "no-store")
		}
		response.Header.Set("X-Content-Type-Options", "nosniff")
		response.Header.Set("Referrer-Policy", "same-origin")
		return response
	}
}

func servePage(host *sdk.Host, request *sdk.Request) *sdk.Response {
	return serveHTML(request.OriginalPath, "", "index.html", pluginVersion(host))
}

func serveAgentPage(host *sdk.Host, request *sdk.Request) *sdk.Response {
	return serveHTML(request.OriginalPath, "/nextemby", "agent.html", pluginVersion(host))
}

func pluginVersion(host *sdk.Host) string {
	if host == nil {
		return "版本未知"
	}
	version := strings.TrimSpace(host.Version())
	if !validPluginVersion(version) {
		return "版本未知"
	}
	return "v" + version
}

func serveHTML(originalPath, suffix, name, version string) *sdk.Response {
	content, err := assets.ReadFile("assets/" + name)
	if err != nil {
		return failure(http.StatusInternalServerError, "找不到观影簿页面")
	}
	base := strings.TrimSuffix(originalPath, "/")
	if !strings.HasPrefix(base, "/") || strings.HasPrefix(base, "//") ||
		strings.ContainsAny(base, "\\\r\n?#") || !strings.HasSuffix(base, routeRoot+suffix) {
		base = routeRoot
	} else {
		base = strings.TrimSuffix(base, suffix)
	}
	base = html.EscapeString(base + "/")
	content = bytes.Replace(content, []byte("<head>"), []byte("<head><base href=\""+base+"\">"), 1)
	content = bytes.ReplaceAll(content, []byte("{{PLUGIN_VERSION}}"), []byte(html.EscapeString(version)))
	response := sdk.Bytes(http.StatusOK, "text/html; charset=utf-8", content)
	response.Header.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'self'; form-action 'self'; base-uri 'self'; object-src 'none'")
	return response
}

func failure(status int, message string) *sdk.Response {
	return sdk.JSON(status, map[string]string{"error": message})
}

type userOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func observedUsers(rows []viewingRow) []userOption {
	userNames := make(map[string]string)
	for _, row := range rows {
		if userNames[row.UserID] == "" {
			userNames[row.UserID] = row.UserName
		}
	}
	users := make([]userOption, 0, len(userNames))
	for id, name := range userNames {
		if name == "" {
			name = id
		}
		users = append(users, userOption{ID: id, Name: name})
	}
	sort.Slice(users, func(i, j int) bool {
		if users[i].Name == users[j].Name {
			return users[i].ID < users[j].ID
		}
		return users[i].Name < users[j].Name
	})
	return users
}

type daySummary struct {
	Date              string  `json:"date"`
	Seconds           int64   `json:"seconds"`
	Plays             int     `json:"plays"`
	TrafficEstimateMB float64 `json:"trafficEstimateMB,omitempty"`
	TrafficPlays      int     `json:"trafficPlays,omitempty"`
}

type periodTotals struct {
	Plays        int   `json:"plays"`
	TotalSeconds int64 `json:"totalSeconds"`
	Titles       int   `json:"titles"`
	Finished     int   `json:"finished"`
}

const dateLayout = "2006-01-02"

func summarize(rows []viewingRow, now time.Time, zone *time.Location, days int, user string) (periodTotals, []daySummary, []viewingRow) {
	local := now.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	daily := make([]daySummary, days)
	positions := make(map[string]int, days)
	for i := range daily {
		d := today.AddDate(0, 0, i-days+1).Format(dateLayout)
		daily[i].Date = d
		positions[d] = i
	}
	titles := make(map[string]bool)
	var stats periodTotals
	recent := make([]viewingRow, 0, 6)
	for _, row := range rows {
		if user != "" && row.UserID != user {
			continue
		}
		index, found := positions[row.StartedAt.In(zone).Format(dateLayout)]
		if !found {
			continue
		}
		daily[index].Plays++
		daily[index].Seconds += row.DurationSeconds
		if amount := row.TrafficEstimateMB; amount > 0 && !math.IsInf(amount, 0) {
			daily[index].TrafficEstimateMB += amount
			daily[index].TrafficPlays++
		}
		stats.Plays++
		stats.TotalSeconds += row.DurationSeconds
		if row.State == "completed" {
			stats.Finished++
		}
		titles[row.ItemID] = true
		if len(recent) < cap(recent) && row.State != "playing" && row.State != "paused" {
			recent = append(recent, row)
		}
	}
	stats.Titles = len(titles)
	return stats, daily, recent
}

func (app *application) active(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	run := app.state.Load()
	if run == nil {
		return failure(http.StatusServiceUnavailable, "观影簿正在启动")
	}
	user := r.Query.Get("user")
	rows := make([]viewingRow, 0)
	for _, entry := range run.history.liveEntries(time.Now()) {
		if user == "" || entry.Row.UserID == user {
			rows = append(rows, entry.Row)
		}
	}
	sortViewingRows(rows)
	return sdk.JSON(http.StatusOK, map[string]any{"rows": rows})
}

func (app *application) overview(host *sdk.Host, r *sdk.Request) *sdk.Response {
	run := app.state.Load()
	if run == nil {
		return failure(http.StatusServiceUnavailable, "观影簿正在启动")
	}
	days := 30
	if raw := r.Query.Get("days"); raw != "" {
		var err error
		days, err = strconv.Atoi(raw)
		if err != nil || days != 7 && days != 30 && days != 90 {
			return failure(http.StatusBadRequest, "统计范围仅支持最近 7、30 或 90 天")
		}
	}
	now := time.Now()
	rows := run.history.rowsAt(now)
	stats, daily, recent := summarize(rows, now, run.zone, days, r.Query.Get("user"))
	for _, row := range recent {
		run.schedule(row.ItemID)
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"version": run.version, "timeZone": run.zone.String(), "users": observedUsers(rows),
		"stats": stats, "daily": daily, "recent": recent, "nextEmbyConfigured": nextEmbyConfigured(host),
	})
}

type recordFilter struct {
	user, kind, q, status, item string
	start, end                  time.Time
}

func readFilter(query url.Values, zone *time.Location) (recordFilter, error) {
	filter := recordFilter{
		user: query.Get("user"), kind: strings.ToLower(query.Get("kind")),
		q:      strings.ToLower(strings.TrimSpace(query.Get("q"))),
		status: strings.ToLower(query.Get("status")), item: query.Get("item"),
	}
	if raw := query.Get("from"); raw != "" {
		date, err := time.ParseInLocation(dateLayout, raw, zone)
		if err != nil {
			return filter, err
		}
		filter.start = date
	}
	if raw := query.Get("to"); raw != "" {
		date, err := time.ParseInLocation(dateLayout, raw, zone)
		if err != nil {
			return filter, err
		}
		filter.end = date.AddDate(0, 0, 1)
	}
	return filter, nil
}

func (f recordFilter) matches(row viewingRow) bool {
	if f.user != "" && row.UserID != f.user || f.item != "" && row.ItemID != f.item {
		return false
	}
	kind := strings.ToLower(row.Kind)
	if f.kind == "other" {
		if kind == "movie" || kind == "episode" {
			return false
		}
	} else if f.kind != "" && f.kind != kind {
		return false
	}
	if f.status != "" && f.status != row.State {
		return false
	}
	if !f.start.IsZero() && row.StartedAt.Before(f.start) || !f.end.IsZero() && !row.StartedAt.Before(f.end) {
		return false
	}
	return f.q == "" || strings.Contains(strings.ToLower(strings.Join([]string{row.Title, row.SeriesName, row.UserName, row.Device, row.Client}, " ")), f.q)
}

const rowsPerPage = 20

func (app *application) records(host *sdk.Host, r *sdk.Request) *sdk.Response {
	run := app.state.Load()
	if run == nil {
		return failure(http.StatusServiceUnavailable, "观影簿正在启动")
	}
	filter, err := readFilter(r.Query, run.zone)
	if err != nil {
		return failure(http.StatusBadRequest, "日期必须使用 YYYY-MM-DD 格式")
	}
	if !filter.start.IsZero() && !filter.end.IsZero() && !filter.start.Before(filter.end) {
		return failure(http.StatusBadRequest, "开始日期应早于或等于结束日期")
	}
	page := 1
	if raw := r.Query.Get("page"); raw != "" {
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 {
			return failure(http.StatusBadRequest, "页码必须为正整数")
		}
	}
	all := run.history.rowsAt(time.Now())
	rows := make([]viewingRow, 0, len(all))
	for _, row := range all {
		if filter.matches(row) {
			rows = append(rows, row)
		}
	}
	pages := max(1, (len(rows)+rowsPerPage-1)/rowsPerPage)
	page = min(page, pages)
	start := (page - 1) * rowsPerPage
	window := rows[start:min(start+rowsPerPage, len(rows))]
	for _, row := range window {
		run.schedule(row.ItemID)
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"timeZone": run.zone.String(), "users": observedUsers(all), "rows": window,
		"total": len(rows), "page": page, "pages": pages, "nextEmbyConfigured": nextEmbyConfigured(host),
	})
}

func (app *application) recordTraffic(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	run := app.state.Load()
	if run == nil {
		return failure(http.StatusServiceUnavailable, "观影簿正在启动")
	}
	run.history.mu.RLock()
	entry, ok := run.history.rows[r.Params["id"]]
	run.history.mu.RUnlock()
	if !ok || entry.Row.EndedAt == nil {
		return failure(http.StatusNotFound, "找不到已结束的播放记录")
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"trafficStatus": entry.Row.TrafficStatus, "trafficEstimateMB": entry.Row.TrafficEstimateMB,
		"trafficEstimateSource": entry.Row.TrafficEstimateSource,
	})
}

func lookupItem(host *sdk.Host, r *sdk.Request, id string) (*sdk.Item, error) {
	parent := r.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	return host.Item(ctx, id)
}

func (app *application) media(host *sdk.Host, r *sdk.Request) *sdk.Response {
	id := r.Params["id"]
	if !validIdentifier(id) {
		return failure(http.StatusBadRequest, "无效的媒体条目 ID")
	}
	item, err := lookupItem(host, r, id)
	if err != nil || !usableItem(item) {
		return sdk.JSON(http.StatusOK, map[string]bool{"available": false})
	}
	if run := app.state.Load(); run != nil {
		run.history.addTitle(id, item)
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"available": true,
		"item": map[string]any{
			"id": item.ID, "name": item.Name, "type": item.Type, "originalTitle": item.OriginalTitle,
			"year": item.Year, "seriesId": item.SeriesID, "seriesName": item.SeriesName,
			"seasonNumber": item.SeasonNumber, "episodeNumber": item.EpisodeNumber,
			"runtimeTicks": item.RuntimeTicks, "providerIds": item.ProviderIDs,
		},
	})
}
