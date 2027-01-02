package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

// 1. 计划任务 TrimDb：按保留月数清理过期播放记录
func (a *app) taskTrimDb(h *sdk.Host, t *sdk.Task) (string, error) {
	months := a.effectiveRetentionMonths(h)
	if months <= 0 {
		return "", sdk.Skip("已设置为永久保留（maxDataAgeMonths <= 0），跳过清理")
	}
	t.Progress(10)
	if a.effectiveBackupOnTrim(h) {
		if _, _, err := a.saveBackupFile(t.Context, h); err != nil {
			h.Warn("清理前自动备份失败", "error", err.Error())
		}
	}
	t.Progress(50)
	cutoff := a.repo.now().AddDate(0, -months, 0)
	deleted, err := a.repo.DeleteOldData(t.Context, cutoff)
	if err != nil {
		return "", err
	}
	t.Progress(100)
	return fmt.Sprintf("已清理 %s 之前的 %d 条过期播放记录", cutoff.Format("2006-01-02"), deleted), nil
}

// 2. 计划任务 RunBackup：导出 Emby 兼容 .tsv 并轮转保留份数
func (a *app) taskRunBackup(h *sdk.Host, t *sdk.Task) (string, error) {
	t.Progress(20)
	msg, _, err := a.saveBackupFile(t.Context, h)
	if err != nil {
		return "", err
	}
	t.Progress(100)
	return msg, nil
}

// 3. 计划任务 SyncDynamicLibs：按热门规则原子同步插件托管动态媒体库
func (a *app) taskSyncDynamicLibs(h *sdk.Host, t *sdk.Task) (string, error) {
	return a.syncDynamicLibraries(t.Context, h, t)
}

func (a *app) syncDynamicLibraries(ctx context.Context, h *sdk.Host, t *sdk.Task) (string, error) {
	if h == nil {
		return "", sdk.Skip("宿主未就绪")
	}
	ui := a.repo.LoadUISettings(ctx)
	activeRules := make([]DynamicLibRule, 0, len(ui.DynamicLibRules))
	for _, rule := range ui.DynamicLibRules {
		if rule.Enabled && strings.TrimSpace(rule.Name) != "" {
			activeRules = append(activeRules, rule)
		}
	}
	if len(activeRules) == 0 {
		if t != nil {
			return "", sdk.Skip("尚未配置启用的热门动态媒体库规则")
		}
		return "尚未配置启用的热门动态媒体库规则", nil
	}

	ignoreShorter := a.effectiveIgnoreShorter(h)
	synced := 0
	var summary []string
	for idx, rule := range activeRules {
		if t != nil {
			t.Progress(float64(idx) / float64(len(activeRules)) * 100)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		rows, err := a.repo.QueryPopularForDynamicLib(ctx, rule.Type, rule.Days, rule.Size, ignoreShorter)
		if err != nil {
			return "", fmt.Errorf("查询热门规则 %q 失败: %w", rule.Name, err)
		}

		// 对于分集（Episode），聚合到归属剧集 SeriesID（若未缓存则向宿主 host.item 回查一次）
		type aggItem struct {
			id     string
			users  int
			plays  int
			dur    int
			latest string
		}
		aggMap := map[string]*aggItem{}
		for _, row := range rows {
			targetID := row.ItemID
			if strings.EqualFold(row.ItemType, "Episode") {
				sid := row.SeriesID
				if sid == "" {
					if it, ierr := h.Item(ctx, row.ItemID); ierr == nil && it != nil && it.SeriesID != "" {
						sid = it.SeriesID
						a.repo.UpsertItemSeries(ctx, row.ItemID, sid, it.SeriesName)
					}
				}
				if sid == "" {
					continue
				}
				targetID = sid
			}
			cur := aggMap[targetID]
			if cur == nil {
				cur = &aggItem{id: targetID}
				aggMap[targetID] = cur
			}
			if row.DistinctUser > cur.users {
				cur.users = row.DistinctUser
			}
			cur.plays += row.PlayCount
			cur.dur += row.TotalDur
			if row.LatestDate > cur.latest {
				cur.latest = row.LatestDate
			}
		}
		ranked := make([]*aggItem, 0, len(aggMap))
		for _, v := range aggMap {
			ranked = append(ranked, v)
		}
		sort.Slice(ranked, func(i, j int) bool {
			if ranked[i].users != ranked[j].users {
				return ranked[i].users > ranked[j].users
			}
			if ranked[i].plays != ranked[j].plays {
				return ranked[i].plays > ranked[j].plays
			}
			if ranked[i].dur != ranked[j].dur {
				return ranked[i].dur > ranked[j].dur
			}
			return ranked[i].latest > ranked[j].latest
		})
		if len(ranked) > rule.Size {
			ranked = ranked[:rule.Size]
		}

		// 过滤已删除的条目，避免替换动态库成员时因失效 ID 报错
		members := make([]sdk.DynamicLibraryMember, 0, len(ranked))
		for _, item := range ranked {
			if _, err := h.Item(ctx, item.id); err != nil {
				continue
			}
			members = append(members, sdk.DynamicLibraryMember{
				ItemID:   item.id,
				Position: len(members) + 1,
			})
		}

		libType := rule.Type
		if libType != "movies" && libType != "tvshows" {
			libType = "mixed"
		}
		desc := fmt.Sprintf("由「播放历史统计」插件按近 %d 天热度自动维护（上限 %d 项）", rule.Days, rule.Size)
		if _, err := h.UpsertDynamicLibrary(ctx, sdk.DynamicLibraryUpsertRequest{
			ExternalID:  rule.ExternalID,
			Name:        rule.Name,
			Type:        libType,
			Kind:        sdk.DynamicKindChart,
			Description: desc,
		}); err != nil {
			return "", fmt.Errorf("创建/更新托管动态库 %q 失败: %w", rule.Name, err)
		}
		res, err := h.ReplaceDynamicMembers(ctx, sdk.DynamicMembersReplaceRequest{
			ExternalID: rule.ExternalID,
			Message:    fmt.Sprintf("近 %d 天热门同步（%d 项）", rule.Days, len(members)),
			Members:    members,
		})
		if err != nil {
			return "", fmt.Errorf("同步托管动态库 %q 成员失败: %w", rule.Name, err)
		}
		synced++
		summary = append(summary, fmt.Sprintf("%s(%d 项)", rule.Name, res.MemberCount))
	}
	if t != nil {
		t.Progress(100)
	}
	return fmt.Sprintf("已同步 %d 个热门动态媒体库：%s", synced, strings.Join(summary, "、")), nil
}

// 4. 计划任务 ActivityNotify：定时推送自上次检查以来的用户活跃汇报
func (a *app) taskActivityNotify(h *sdk.Host, t *sdk.Task) (string, error) {
	now := a.repo.now()
	since := now.Add(-24 * time.Hour)
	if raw, ok, _ := a.repo.GetKV(t.Context, "last_activity_notify_unix"); ok {
		if sec, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && sec > 0 {
			since = time.Unix(sec, 0).In(a.zone)
		}
	}
	t.Progress(25)
	rows, err := a.repo.QueryActivitySince(t.Context, since, a.effectiveIgnoreShorter(h))
	if err != nil {
		return "", err
	}
	_ = a.repo.SetKV(t.Context, "last_activity_notify_unix", strconv.FormatInt(now.Unix(), 10))
	if len(rows) == 0 {
		t.Progress(100)
		return "", sdk.Skip("自上次检查以来无新增播放记录")
	}

	_, _ = a.users.ensure(t.Context, h)
	var sb strings.Builder
	fmt.Fprintf(&sb, "统计区间：%s ~ %s\n", since.Format("01-02 15:04"), now.Format("01-02 15:04"))
	lastUser := ""
	for _, row := range rows {
		if row.UserID != lastUser {
			uname := row.UserID
			if u, ok := a.users.lookup(t.Context, h, row.UserID); ok && u.Name != "" {
				uname = u.Name
			}
			if uname == "" {
				uname = "未知用户"
			}
			fmt.Fprintf(&sb, "\n%s\n", uname)
			lastUser = row.UserID
		}
		fmt.Fprintf(&sb, " - (%s) %s (%s)\n", row.ItemType, row.ItemName, formatHMS(row.PlayTime))
	}

	t.Progress(75)
	res, err := h.Notify(t.Context, sdk.NotifyRequest{
		Title:    "用户活跃定时汇报",
		Body:     sb.String(),
		Severity: "info",
		Tag:      "user_activity",
	})
	if err != nil {
		return "", err
	}
	t.Progress(100)
	if !res.HasSubscriber {
		return "", sdk.Skip("未开启「插件通知（plugin.notification）」接收渠道")
	}
	return fmt.Sprintf("已推送用户活跃汇报（共 %d 项观看记录）", len(rows)), nil
}

// 5. 计划任务 NewMediaNotify：汇总自上次检查以来的新入库媒体并推送
func (a *app) taskNewMediaNotify(h *sdk.Host, t *sdk.Task) (string, error) {
	now := a.repo.now()
	sinceUnix := now.Add(-24 * time.Hour).Unix()
	if raw, ok, _ := a.repo.GetKV(t.Context, "last_new_media_notify_unix"); ok {
		if sec, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && sec > 0 {
			sinceUnix = sec
		}
	}
	t.Progress(25)
	items, maxAt, err := a.repo.DrainNewMediaSince(t.Context, sinceUnix)
	if err != nil {
		return "", err
	}
	if maxAt < now.Unix() {
		maxAt = now.Unix()
	}
	_ = a.repo.SetKV(t.Context, "last_new_media_notify_unix", strconv.FormatInt(maxAt, 10))
	if len(items) == 0 {
		t.Progress(100)
		return "", sdk.Skip("自上次检查以来无新入库媒体")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "自 %s 以来新增 %d 项媒体：\n", time.Unix(sinceUnix, 0).In(a.zone).Format("01-02 15:04"), len(items))
	lastLib := ""
	for _, it := range items {
		if it.LibraryName != lastLib {
			fmt.Fprintf(&sb, "\n%s\n", it.LibraryName)
			lastLib = it.LibraryName
		}
		if strings.EqualFold(it.ItemType, "Episode") && it.SeriesName != "" {
			fmt.Fprintf(&sb, " - (Episode) %s - S%02dE%02d - %s\n", it.SeriesName, it.SeasonNum, it.EpisodeNum, it.Name)
		} else if it.Year > 0 {
			fmt.Fprintf(&sb, " - (%s) %s (%d)\n", it.ItemType, it.Name, it.Year)
		} else {
			fmt.Fprintf(&sb, " - (%s) %s\n", it.ItemType, it.Name)
		}
	}

	t.Progress(75)
	res, err := h.Notify(t.Context, sdk.NotifyRequest{
		Title:    "新片入库汇总汇报",
		Body:     sb.String(),
		Severity: "info",
		Tag:      "new_media",
	})
	if err != nil {
		return "", err
	}
	a.repo.PruneNewMediaBefore(t.Context, maxAt)
	t.Progress(100)
	if !res.HasSubscriber {
		return "", sdk.Skip("未开启「插件通知（plugin.notification）」接收渠道")
	}
	return fmt.Sprintf("已推送新片入库汇总（共 %d 项）", len(items)), nil
}

func formatHMS(sec int) string {
	if sec < 0 {
		sec = 0
	}
	days := sec / 86400
	sec %= 86400
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if days > 0 {
		return fmt.Sprintf("%d天 %02d:%02d:%02d", days, h, m, s)
	}
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}
