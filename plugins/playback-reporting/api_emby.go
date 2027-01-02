package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

// ───────── 19 个 Emby Playback Reporting（2.1.0.7）完全兼容接口 (/user_usage_stats/*) ─────────

func (a *app) parseEndDate(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return a.repo.now()
	}
	if t, err := time.ParseInLocation("2006-01-02", s, a.zone); err == nil {
		return t
	}
	if t, ok := a.repo.parseStoredDateTime(s); ok {
		return t
	}
	return a.repo.now()
}

func parseIntQuery(r *sdk.Request, key string, fallback int) int {
	raw := strings.TrimSpace(r.Query.Get(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

func parseCSVQuery(r *sdk.Request, keys ...string) []string {
	for _, k := range keys {
		if raw := strings.TrimSpace(r.Query.Get(k)); raw != "" {
			parts := strings.Split(raw, ",")
			out := make([]string, 0, len(parts))
			for _, p := range parts {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, p)
				}
			}
			return out
		}
	}
	return nil
}

// 1. GET /user_usage_stats/session_list
func (a *app) handleEmbySessionList(h *sdk.Host, r *sdk.Request) *sdk.Response {
	sessions, err := h.ListSessions(r.Context)
	if err != nil {
		return sdk.JSON(http.StatusOK, []any{})
	}
	now := time.Now().UTC()
	out := make([]map[string]any, 0, len(sessions))
	for _, s := range sessions {
		lastActive := "00.00:00:00"
		if s.LastActivityAt > 0 {
			diff := now.Sub(time.Unix(s.LastActivityAt, 0).UTC())
			if diff < 0 {
				diff = 0
			}
			days := int(diff / (24 * time.Hour))
			diff -= time.Duration(days) * 24 * time.Hour
			hrs := int(diff / time.Hour)
			diff -= time.Duration(hrs) * time.Hour
			mins := int(diff / time.Minute)
			diff -= time.Duration(mins) * time.Minute
			secs := int(diff / time.Second)
			lastActive = fmt.Sprintf("%02d.%02d:%02d:%02d", days, hrs, mins, secs)
		}

		var playState any
		if s.PlayState != nil {
			playState = map[string]any{
				"PositionTicks":       s.PlayState.PositionTicks,
				"IsPaused":            s.PlayState.IsPaused,
				"PlayMethod":          s.PlayState.PlayMethod,
				"MediaSourceId":       s.PlayState.MediaSourceID,
				"PlaySessionId":       s.PlayState.PlaySessionID,
				"AudioStreamIndex":    s.PlayState.AudioStreamIndex,
				"SubtitleStreamIndex": s.PlayState.SubtitleStreamIndex,
			}
		}
		var nowPlaying any
		if s.NowPlayingItem != nil {
			it := s.NowPlayingItem
			np := map[string]any{
				"Id":                it.ID,
				"Name":              it.Name,
				"OriginalTitle":     it.OriginalTitle,
				"Type":              it.Type,
				"ProductionYear":    it.Year,
				"RunTimeTicks":      it.RuntimeTicks,
				"SeriesId":          it.SeriesID,
				"SeriesName":        it.SeriesName,
				"SeasonId":          it.SeasonID,
				"ParentId":          it.ParentID,
				"ParentIndexNumber": it.SeasonNumber,
				"IndexNumber":       it.EpisodeNumber,
				"Bitrate":           it.Bitrate,
				"Container":         it.Container,
				"MediaStreams":      it.MediaStreams,
			}
			if it.PrimaryImageTag != "" {
				np["ImageTags"] = map[string]string{"Primary": it.PrimaryImageTag}
			}
			nowPlaying = np
		}

		embyUID := s.EmbyUserID
		if embyUID == "" {
			embyUID = s.UserID
		}
		hasImg := ""
		if s.HasAvatar {
			hasImg = "1"
		}
		out = append(out, map[string]any{
			"TranscodingInfo":  nil, // NovaEmby 不支持转码，显式保留 null 兼容原版结构
			"PlayState":        playState,
			"NowPlayingItem":   nowPlaying,
			"device_name":      s.DeviceName,
			"client_name":      s.Client,
			"app_icon":         "",
			"app_version":      s.AppVersion,
			"has_user":         embyUID != "",
			"user_id":          embyUID,
			"user_name":        s.UserName,
			"has_image":        hasImg,
			"has_avatar":       s.HasAvatar,
			"remote_address":   s.RemoteAddr,
			"last_active":      lastActive,
			"last_activity_at": s.LastActivityAt,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

// 2. GET /user_usage_stats/PlayActivity
func (a *app) handleEmbyPlayActivity(h *sdk.Host, r *sdk.Request) *sdk.Response {
	days := parseIntQuery(r, "days", 28)
	if days <= 0 {
		days = 28
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	types := parseCSVQuery(r, "filter", "Filter")
	dataType := strings.TrimSpace(r.Query.Get("data_type"))
	if dataType == "" {
		dataType = "time"
	}

	ignoreShorter := a.effectiveIgnoreShorter(h)
	usage, err := a.repo.GetUsageForDays(r.Context, days, endDate, types, dataType, ignoreShorter)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	usage["labels_user"] = map[string]int{}

	_, _, startDay, endDay := dateRangeBounds(days, endDate)
	dateKeys := make([]string, 0, days)
	for cur := startDay; !cur.After(endDay); cur = cur.AddDate(0, 0, 1) {
		dateKeys = append(dateKeys, cur.Format("2006-01-02"))
	}

	out := make([]map[string]any, 0, len(usage))
	for uid, dayMap := range usage {
		filled := make(map[string]int, len(dateKeys))
		for _, dk := range dateKeys {
			filled[dk] = dayMap[dk]
		}
		uname := uid
		if uid == "labels_user" {
			uname = "labels_user"
		} else if u, ok := a.users.lookup(r.Context, h, uid); ok && u.Name != "" {
			uname = u.Name
		}
		out = append(out, map[string]any{
			"user_id":    uid,
			"user_name":  uname,
			"user_usage": filled,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(fmt.Sprint(out[i]["user_name"])) < strings.ToLower(fmt.Sprint(out[j]["user_name"]))
	})
	return sdk.JSON(http.StatusOK, out)
}

// 3. GET /user_usage_stats/{UserID}/{Date}/GetItems
func (a *app) handleEmbyUserDateItems(h *sdk.Host, r *sdk.Request) *sdk.Response {
	rawUID := strings.TrimSpace(r.Params["UserID"])
	dateStr := strings.TrimSpace(r.Params["Date"])
	if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "Date 格式应为 yyyy-MM-dd"})
	}
	types := parseCSVQuery(r, "filter", "Filter")
	matchIDs := a.users.matchUserIDs(r.Context, h, rawUID)
	items, err := a.repo.GetUsageForUserDate(r.Context, dateStr, matchIDs, types, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	userName := "unknown"
	hasImage := false
	if u, ok := a.users.lookup(r.Context, h, rawUID); ok {
		userName = u.Name
		hasImage = u.HasAvatar
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"has_image": hasImage,
		"user_name": userName,
		"user_id":   rawUID,
		"activity":  items,
	})
}

// 4. GET /user_usage_stats/user_activity
func (a *app) handleEmbyUserActivity(h *sdk.Host, r *sdk.Request) *sdk.Response {
	days := parseIntQuery(r, "days", 30)
	if days <= 0 {
		days = 30
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	rows, err := a.repo.GetUserReport(r.Context, days, endDate, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	now := a.repo.now()
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		uname := "Not Known"
		hasImg := false
		if u, ok := a.users.lookup(r.Context, h, row.UserID); ok {
			uname = u.Name
			hasImg = u.HasAvatar
		}
		lastSeen := "just now"
		if !row.LatestDate.IsZero() {
			if s := formatEmbyDuration(now.Sub(row.LatestDate)); s != "" {
				lastSeen = s
			}
		}
		totalPlayTime := formatEmbyDuration(time.Duration(row.TotalTime) * time.Second)
		if totalPlayTime == "" {
			totalPlayTime = "< 1m"
		}
		itemIDInt, _ := strconv.ParseInt(row.ItemID, 10, 64)
		out = append(out, map[string]any{
			"latest_date":     row.LatestDate.Format(time.RFC3339),
			"user_id":         row.UserID,
			"user_name":       uname,
			"has_image":       hasImg,
			"last_seen":       lastSeen,
			"total_count":     row.TotalCount,
			"total_time":      row.TotalTime,
			"total_play_time": totalPlayTime,
			"item_name":       row.ItemName,
			"client_name":     row.ClientName,
			"item_id":         itemIDInt,
			"item_id_str":     row.ItemID,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

func formatEmbyDuration(d time.Duration) string {
	if d < time.Minute {
		return ""
	}
	totalDays := int(d.Hours() / 24)
	var b strings.Builder
	if totalDays > 365 {
		fmt.Fprintf(&b, "%dy ", totalDays/365)
	}
	if rem := totalDays % 365; rem > 7 {
		fmt.Fprintf(&b, "%dw ", rem/7)
	}
	if rem := totalDays % 7; rem > 0 {
		fmt.Fprintf(&b, "%dd ", rem)
	}
	hours := int(d.Hours()) % 24
	if hours > 0 {
		fmt.Fprintf(&b, "%dh ", hours)
	}
	mins := int(d.Minutes()) % 60
	if mins > 0 {
		fmt.Fprintf(&b, "%dm ", mins)
	}
	return strings.TrimSpace(b.String())
}

// 5. GET /user_usage_stats/UserPlaylist
func (a *app) handleEmbyUserPlaylist(h *sdk.Host, r *sdk.Request) *sdk.Response {
	days := parseIntQuery(r, "days", 30)
	if days <= 0 {
		days = 30
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	rawUID := strings.TrimSpace(r.Query.Get("user_id"))
	var matchIDs []string
	if rawUID != "" {
		matchIDs = a.users.matchUserIDs(r.Context, h, rawUID)
	}
	agg := strings.EqualFold(strings.TrimSpace(r.Query.Get("aggregate_data")), "true") || strings.TrimSpace(r.Query.Get("aggregate_data")) == "1"
	filterName := strings.TrimSpace(r.Query.Get("filter_name"))
	types := parseCSVQuery(r, "filter", "Filter")

	rows, err := a.repo.GetUserPlaylistReport(r.Context, days, endDate, matchIDs, filterName, agg, types, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		uname := "unknown"
		hasImg := false
		if u, ok := a.users.lookup(r.Context, h, row.UserID); ok {
			uname = u.Name
			hasImg = u.HasAvatar
		}
		itemIDInt, _ := strconv.ParseInt(row.ItemID, 10, 64)
		out = append(out, map[string]any{
			"date":           row.Date,
			"time":           row.Time,
			"user_id":        row.UserID,
			"user_name":      uname,
			"user_has_image": hasImg,
			"item_name":      row.ItemName,
			"item_id":        itemIDInt,
			"item_id_str":    row.ItemID,
			"item_type":      row.ItemType,
			"duration":       strconv.Itoa(row.Duration),
			"duration_sec":   row.Duration,
			"remote_address": row.RemoteAddress,
			"client_name":    row.ClientName,
			"device_name":    row.DeviceName,
			"method":         row.Method,
			"rowid":          row.RowID,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

// 6. GET /user_usage_stats/HourlyReport
func (a *app) handleEmbyHourlyReport(h *sdk.Host, r *sdk.Request) *sdk.Response {
	days := parseIntQuery(r, "days", 28)
	if days <= 0 {
		days = 28
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	rawUID := strings.TrimSpace(r.Query.Get("user_id"))
	var matchIDs []string
	if rawUID != "" {
		matchIDs = a.users.matchUserIDs(r.Context, h, rawUID)
	}
	types := parseCSVQuery(r, "filter", "Filter")
	report, err := a.repo.GetHourlyUsageReport(r.Context, matchIDs, days, endDate, types, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, report)
}

// 7. GET /user_usage_stats/{BreakdownType}/BreakdownReport
func (a *app) handleEmbyBreakdownReport(h *sdk.Host, r *sdk.Request) *sdk.Response {
	btype := strings.TrimSpace(r.Params["BreakdownType"])
	days := parseIntQuery(r, "days", 28)
	if days <= 0 {
		days = 28
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	rawUID := strings.TrimSpace(r.Query.Get("user_id"))
	var matchIDs []string
	if rawUID != "" {
		matchIDs = a.users.matchUserIDs(r.Context, h, rawUID)
	}
	items, err := a.repo.GetBreakdownReport(r.Context, matchIDs, days, endDate, btype, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	if strings.EqualFold(btype, "UserId") {
		for i := range items {
			if u, ok := a.users.lookup(r.Context, h, items[i].Label); ok && u.Name != "" {
				items[i].Label = u.Name
			} else if items[i].Label == "" {
				items[i].Label = "unknown"
			}
		}
	}
	return sdk.JSON(http.StatusOK, items)
}

// 8. GET /user_usage_stats/TvShowsReport
func (a *app) handleEmbyTvShowsReport(h *sdk.Host, r *sdk.Request) *sdk.Response {
	days := parseIntQuery(r, "days", 28)
	if days <= 0 {
		days = 28
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	rawUID := strings.TrimSpace(r.Query.Get("user_id"))
	var matchIDs []string
	if rawUID != "" {
		matchIDs = a.users.matchUserIDs(r.Context, h, rawUID)
	}
	items, err := a.repo.GetTvShowsReport(r.Context, matchIDs, days, endDate, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, items)
}

// 9. GET /user_usage_stats/MoviesReport
func (a *app) handleEmbyMoviesReport(h *sdk.Host, r *sdk.Request) *sdk.Response {
	days := parseIntQuery(r, "days", 28)
	if days <= 0 {
		days = 28
	}
	endDate := a.parseEndDate(r.Query.Get("end_date"))
	rawUID := strings.TrimSpace(r.Query.Get("user_id"))
	var matchIDs []string
	if rawUID != "" {
		matchIDs = a.users.matchUserIDs(r.Context, h, rawUID)
	}
	items, err := a.repo.GetMoviesReport(r.Context, matchIDs, days, endDate, a.effectiveIgnoreShorter(h))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, items)
}

// 10. GET /user_usage_stats/type_filter_list
func (a *app) handleEmbyTypeFilterList(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	list, err := a.repo.GetTypeFilterList(r.Context)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, list)
}

// 11. GET /user_usage_stats/user_list
func (a *app) handleEmbyUserList(h *sdk.Host, r *sdk.Request) *sdk.Response {
	ignored, _ := a.repo.GetIgnoredUsers(r.Context)
	ignoredSet := map[string]bool{}
	for _, id := range ignored {
		ignoredSet[normalizeUUIDKey(id)] = true
	}
	users, err := a.users.ensure(r.Context, h)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		eid := normalizeUUIDKey(u.EmbyID)
		if eid == "" {
			eid = normalizeUUIDKey(u.ID)
		}
		inList := ignoredSet[eid] || ignoredSet[normalizeUUIDKey(u.ID)]
		out = append(out, map[string]any{
			"name":       u.Name,
			"id":         eid,
			"in_list":    inList,
			"has_avatar": u.HasAvatar,
			"is_admin":   u.IsAdmin,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

// 12. GET /user_usage_stats/user_manage/{Action}/{Id}
func (a *app) handleEmbyUserManage(h *sdk.Host, r *sdk.Request) *sdk.Response {
	action := strings.ToLower(strings.TrimSpace(r.Params["Action"]))
	id := strings.TrimSpace(r.Params["Id"])
	if action == "remove_unknown" {
		users, err := a.users.ensure(r.Context, h)
		if err != nil {
			return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": "读取用户列表失败: " + err.Error()})
		}
		known := make([]string, 0, len(users)*2)
		for _, u := range users {
			if u.EmbyID != "" {
				known = append(known, u.EmbyID)
			}
			if u.ID != "" {
				known = append(known, u.ID)
			}
		}
		removed, err := a.repo.RemoveUnknownUsers(r.Context, known)
		if err != nil {
			return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		return sdk.JSON(http.StatusOK, removed)
	}
	canonID := a.users.canonicalUserID(r.Context, h, id)
	if err := a.repo.ManageIgnoredUser(r.Context, action, canonID); err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, 1)
}

// 13. POST /user_usage_stats/submit_custom_query
func (a *app) handleEmbyCustomQuery(h *sdk.Host, r *sdk.Request) *sdk.Response {
	var in struct {
		CustomQueryString string `json:"CustomQueryString"`
		ReplaceUserId     bool   `json:"ReplaceUserId"`
	}
	if err := json.Unmarshal(r.Body, &in); err != nil {
		return sdk.JSON(http.StatusBadRequest, CustomQueryResult{
			Columns: []string{}, Results: [][]string{}, Message: "请求体不是有效的 JSON",
		})
	}
	allowWrite := h != nil && h.Config().Bool("allowCustomSqlWrite")
	res := a.repo.RunCustomQuery(r.Context, in.CustomQueryString, allowWrite)

	if in.ReplaceUserId && len(res.Columns) > 0 {
		userColIdx := -1
		for i, c := range res.Columns {
			if strings.EqualFold(c, "UserId") {
				userColIdx = i
				break
			}
		}
		if userColIdx >= 0 {
			res.Columns[userColIdx] = "UserName"
			_, _ = a.users.ensure(r.Context, h)
			for i := range res.Results {
				if userColIdx < len(res.Results[i]) {
					if u, ok := a.users.lookup(r.Context, h, res.Results[i][userColIdx]); ok && u.Name != "" {
						res.Results[i][userColIdx] = u.Name
					}
				}
			}
		}
	}
	return sdk.JSON(http.StatusOK, res)
}

// 14. GET /user_usage_stats/save_backup
func (a *app) handleEmbySaveBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	msg, _, err := a.saveBackupFile(r.Context, h)
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, []string{"备份失败: " + err.Error()})
	}
	return sdk.JSON(http.StatusOK, []string{msg})
}

// 15. GET /user_usage_stats/load_backup（严格限制在 DataDir/backups 目录内，杜绝路径穿越）
func (a *app) handleEmbyLoadBackup(h *sdk.Host, r *sdk.Request) *sdk.Response {
	rawName := strings.TrimSpace(r.Query.Get("backupfile"))
	if rawName == "" {
		return sdk.JSON(http.StatusBadRequest, []string{"请提供 backupfile 文件名"})
	}
	fullPath, err := a.safeBackupPath(h, rawName)
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, []string{err.Error()})
	}
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return sdk.JSON(http.StatusNotFound, []string{"备份文件不存在"})
	}
	imported, skipped, err := a.repo.ImportTSV(r.Context, string(data))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, []string{"导入失败: " + err.Error()})
	}
	return sdk.JSON(http.StatusOK, []string{fmt.Sprintf("Backup loaded %d items (skipped %d duplicates)", imported, skipped)})
}

// 16. POST /user_usage_stats/import_backup（完整实现：浏览器/第三方直接上传 .tsv 文本增量导入）
func (a *app) handleEmbyImportBackup(_ *sdk.Host, r *sdk.Request) *sdk.Response {
	if len(r.Body) == 0 {
		return sdk.JSON(http.StatusBadRequest, map[string]any{"error": "上传内容为空"})
	}
	imported, skipped, err := a.repo.ImportTSV(r.Context, string(r.Body))
	if err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]any{"error": "导入失败: " + err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]any{
		"imported": imported,
		"skipped":  skipped,
		"message":  fmt.Sprintf("已导入 %d 条记录（跳过 %d 条重复/无效行）", imported, skipped),
	})
}

// 17. GET /user_usage_stats/get_items
func (a *app) handleEmbyGetItems(h *sdk.Host, r *sdk.Request) *sdk.Response {
	parent := strings.TrimSpace(r.Query.Get("parent"))
	filter := strings.TrimSpace(r.Query.Get("filter"))
	offset := parseIntQuery(r, "offset", 0)
	limit := parseIntQuery(r, "limit", 500)

	req := sdk.BrowseItemsRequest{Offset: offset, Limit: limit}
	switch {
	case parent != "" && parent != "0":
		req.Mode = "children"
		req.ParentID = parent
	case filter != "":
		req.Mode = "search"
		req.Query = filter
		req.Types = []string{"Movie", "Series", "Video"}
	default:
		req.Mode = "libraries"
	}
	res, err := h.BrowseItems(r.Context, req)
	if err != nil {
		return sdk.JSON(http.StatusOK, []any{})
	}
	out := make([]map[string]any, 0, len(res.Items))
	for _, it := range res.Items {
		name := it.Name
		if strings.EqualFold(it.Type, "Episode") {
			ep := 0
			if it.EpisodeNumber != nil {
				ep = *it.EpisodeNumber
			}
			name = fmt.Sprintf("%02d - %s", ep, it.Name)
		} else if strings.EqualFold(it.Type, "Season") {
			sn := 0
			if it.SeasonNumber != nil {
				sn = *it.SeasonNumber
			}
			name = fmt.Sprintf("%02d - %s", sn, it.Name)
		}
		idInt, _ := strconv.ParseInt(it.ID, 10, 64)
		out = append(out, map[string]any{
			"Id":        idInt,
			"IdStr":     it.ID,
			"Name":      name,
			"ItemType":  it.Type,
			"Series":    it.SeriesName,
			"Season":    it.SeasonName,
			"Year":      it.Year,
			"IsFolder":  it.IsFolder,
			"LibraryId": it.LibraryID,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

// 18. GET /user_usage_stats/get_item_stats
func (a *app) handleEmbyGetItemStats(h *sdk.Host, r *sdk.Request) *sdk.Response {
	id := strings.TrimSpace(r.Query.Get("id"))
	if id == "" {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "缺少 id 参数"})
	}
	// 聚合分页返回全部用户以保持与原版 Emby 扁平数组格式一致（单次内部按 200 分页）
	details := make([]map[string]any, 0)
	offset := 0
	const pageSize = 200
	for {
		res, err := h.ItemUserStats(r.Context, sdk.ItemUserStatsRequest{
			ItemID: id, Offset: offset, Limit: pageSize,
		})
		if err != nil {
			if len(details) > 0 {
				break
			}
			return sdk.JSON(http.StatusNotFound, []any{})
		}
		for _, u := range res.Users {
			playedStr := "False"
			if u.Played {
				playedStr = "True"
			}
			lastPlayed := ""
			if u.LastPlayedAt > 0 {
				lastPlayed = time.Unix(u.LastPlayedAt, 0).In(a.zone).Format("2006-01-02 15:04:05")
			}
			row := map[string]any{
				"name":        u.UserName,
				"user_id":     u.EmbyUserID,
				"has_avatar":  u.HasAvatar,
				"played":      playedStr,
				"play_count":  strconv.Itoa(u.PlayCount),
				"last_played": lastPlayed,
			}
			if u.HasChildStats {
				row["child_stats"] = fmt.Sprintf("%d/%d", u.ChildWatched, u.ChildTotal)
				row["child_watched"] = u.ChildWatched
				row["child_total"] = u.ChildTotal
			}
			details = append(details, row)
		}
		if len(res.Users) < pageSize || int64(offset+len(res.Users)) >= res.Total {
			break
		}
		offset += len(res.Users)
	}
	return sdk.JSON(http.StatusOK, details)
}

// 19. GET /user_usage_stats/get_item_path
func (a *app) handleEmbyGetItemPath(h *sdk.Host, r *sdk.Request) *sdk.Response {
	id := strings.TrimSpace(r.Query.Get("id"))
	if id == "" {
		return sdk.JSON(http.StatusBadRequest, []any{})
	}
	res, err := h.BrowseItems(r.Context, sdk.BrowseItemsRequest{Mode: "ancestors", ItemID: id})
	if err != nil {
		return sdk.JSON(http.StatusOK, []any{})
	}
	out := make([]map[string]any, 0, len(res.Items))
	for _, it := range res.Items {
		idInt, _ := strconv.ParseInt(it.ID, 10, 64)
		out = append(out, map[string]any{
			"Id":       idInt,
			"IdStr":    it.ID,
			"Name":     it.Name,
			"ItemType": it.Type,
		})
	}
	return sdk.JSON(http.StatusOK, out)
}

// ───── 备份目录与文件轮转辅助 ─────

func (a *app) backupsDir(h *sdk.Host) string {
	base := a.dataDir
	if base == "" && h != nil {
		base = h.DataDir()
	}
	return filepath.Join(base, "backups")
}

func (a *app) safeBackupPath(h *sdk.Host, raw string) (string, error) {
	// 仅取 basename 且校验不含路径分隔符或 ..，严格限制在 DataDir/backups/ 内
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("无效的备份文件名（仅允许指定 backups 目录下的文件名）")
	}
	dir := a.backupsDir(h)
	full := filepath.Join(dir, name)
	rel, err := filepath.Rel(dir, full)
	if err != nil || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
		return "", fmt.Errorf("非法备份路径")
	}
	return full, nil
}

func (a *app) saveBackupFile(ctx context.Context, h *sdk.Host) (string, string, error) {
	dir := a.backupsDir(h)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	content, count, err := a.repo.ExportTSV(ctx)
	if err != nil {
		return "", "", err
	}
	fileName := fmt.Sprintf("PlaybackReportingBackup-%s.tsv", a.repo.now().Format("20060102-150405"))
	fullPath := filepath.Join(dir, fileName)
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		return "", "", err
	}
	a.pruneBackups(h, dir)
	return fmt.Sprintf("已导出 %d 条记录至 %s", count, fileName), fileName, nil
}

func (a *app) pruneBackups(h *sdk.Host, dir string) {
	maxFiles := a.effectiveMaxBackups(h)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileItem struct {
		name    string
		modTime time.Time
	}
	var files []fileItem
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".tsv") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, fileItem{name: e.Name(), modTime: info.ModTime()})
		}
	}
	if len(files) <= maxFiles {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	for _, old := range files[maxFiles:] {
		_ = os.Remove(filepath.Join(dir, old.name))
	}
}
