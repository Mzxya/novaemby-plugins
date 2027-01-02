package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

func newTestApp(t *testing.T) *app {
	t.Helper()
	dir := t.TempDir()
	zone := time.FixedZone("CST", 8*3600)
	repo, err := OpenRepo(filepath.Join(dir, "playback_reporting.db"), zone)
	if err != nil {
		t.Fatalf("OpenRepo 失败: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	uc := newUserCache()
	uc.loadedAt = time.Now()
	uc.list = []sdk.HostUser{
		{ID: "11111111111111111111111111111111", EmbyID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Alice", HasAvatar: true, IsAdmin: true},
		{ID: "22222222222222222222222222222222", EmbyID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "Bob", HasAvatar: false},
	}
	for _, u := range uc.list {
		uc.byID[normalizeUUIDKey(u.ID)] = u
		uc.byEmby[normalizeUUIDKey(u.EmbyID)] = u
	}

	return &app{
		repo:       repo,
		users:      uc,
		tracker:    newPlaybackTracker(repo, uc),
		zone:       zone,
		dataDir:    dir,
		serverName: "TestNova",
		version:    "1.0.0",
	}
}

func TestManifestRoutesMatchHandlers(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("读取 manifest.json 失败: %v", err)
	}
	var man struct {
		Routes []struct {
			Method string `json:"method"`
			Path   string `json:"path"`
			Auth   string `json:"auth"`
		} `json:"routes"`
		Tasks []struct {
			Key string `json:"key"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatalf("解析 manifest.json 失败: %v", err)
	}
	if len(man.Routes) > 50 {
		t.Fatalf("路由数 %d 超过宿主上限 50", len(man.Routes))
	}
	a := &app{}
	handlers := a.routes()
	for _, r := range man.Routes {
		if r.Auth != "admin" {
			t.Errorf("路由 %s %s 应要求 admin 鉴权，实际 %q", r.Method, r.Path, r.Auth)
		}
		key := strings.ToUpper(r.Method) + " " + r.Path
		if handlers[key] == nil {
			t.Errorf("manifest 声明了路由 %q，但 app.routes() 未注册对应 handler", key)
		}
	}
	if len(man.Routes) != len(handlers) {
		t.Errorf("manifest 路由数(%d) 与 app.routes() 注册数(%d) 不一致", len(man.Routes), len(handlers))
	}
	for _, tk := range man.Tasks {
		if len(tk.Key) > 16 {
			t.Errorf("任务 key %q 超过 16 字符限制", tk.Key)
		}
	}
}

func TestTrackerPauseDurationAndTimeout(t *testing.T) {
	a := newTestApp(t)
	base := time.Date(2027, 1, 2, 20, 0, 0, 0, a.zone)

	send := func(name string, p playbackEventPayload) {
		b, _ := json.Marshal(p)
		a.tracker.handleEvent(nil, sdk.Event{Name: name, At: p.At, Data: b})
	}

	// 开始播放 -> 60s 后暂停 -> 暂停 40s 后继续 -> 再看 100s 后停止 => 总时长 200s, 暂停 40s, 净时长 160s
	sess := playingSessionEvent{
		SessionID:  "s1",
		UserID:     "11111111111111111111111111111111",
		EmbyUserID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		UserName:   "Alice",
		ItemID:     1001,
		SeriesID:   500,
		PlayMethod: "DirectPlay",
		Client:     "Infuse",
		DeviceName: "Apple TV",
		RemoteAddr: "192.168.1.10",
		StartedAt:  base,
	}
	send("playback.started", playbackEventPayload{Session: sess, ItemType: "Movie", ItemName: "流浪地球", At: base})

	sessPaused := sess
	sessPaused.IsPaused = true
	send("playback.paused", playbackEventPayload{Session: sessPaused, ItemType: "Movie", ItemName: "流浪地球", At: base.Add(60 * time.Second)})

	sessResumed := sess
	sessResumed.IsPaused = false
	send("playback.paused", playbackEventPayload{Session: sessResumed, ItemType: "Movie", ItemName: "流浪地球", At: base.Add(100 * time.Second)})
	send("playback.stopped", playbackEventPayload{Session: sessResumed, ItemType: "Movie", ItemName: "流浪地球", At: base.Add(200 * time.Second)})

	var playDur, pauseDur int
	var uid, itemName, method, remote string
	err := a.repo.db.QueryRow(`SELECT UserId, ItemName, PlaybackMethod, PlayDuration, PauseDuration, RemoteAddress FROM PlaybackActivity`).
		Scan(&uid, &itemName, &method, &playDur, &pauseDur, &remote)
	if err != nil {
		t.Fatalf("查询记录失败: %v", err)
	}
	if uid != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || itemName != "流浪地球" || method != "DirectPlay" || remote != "192.168.1.10" {
		t.Fatalf("记录字段异常: uid=%s name=%s method=%s ip=%s", uid, itemName, method, remote)
	}
	if playDur != 200 || pauseDur != 40 {
		t.Fatalf("期望 PlayDuration=200 PauseDuration=40，实际 %d / %d", playDur, pauseDur)
	}
}

func TestReportsAndEmbyCompatEndpoints(t *testing.T) {
	a := newTestApp(t)
	now := time.Date(2027, 1, 2, 18, 0, 0, 0, a.zone)
	a.repo.nowFunc = func() time.Time { return now }
	ctx := context.Background()

	// 插入测试数据（含跨小时播放：2027-01-02 22:50:00 持续 1200 秒 -> 22点 600s + 23点 600s）
	rows := []PlaybackActivityRow{
		{
			DateCreated: "2027-01-02 22:50:00.0000000", UserId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			ItemId: "101", ItemType: "Movie", ItemName: "沙丘", PlaybackMethod: "DirectPlay",
			ClientName: "Infuse", DeviceName: "Apple TV", PlayDuration: 1500, PauseDuration: 300, RemoteAddress: "10.0.0.1",
		},
		{
			DateCreated: "2027-01-02 14:10:00.0000000", UserId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			ItemId: "201", ItemType: "Episode", ItemName: "三体 - s01e01 - 科学边界", PlaybackMethod: "DirectStream",
			ClientName: "NovaEmby Web", DeviceName: "Chrome", PlayDuration: 2400, PauseDuration: 0, RemoteAddress: "10.0.0.1",
		},
		{
			DateCreated: "2027-01-01 10:00:00.0000000", UserId: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			ItemId: "101", ItemType: "Movie", ItemName: "沙丘", PlaybackMethod: "DirectPlay",
			ClientName: "VidHub", DeviceName: "iPad", PlayDuration: 3000, PauseDuration: 0, RemoteAddress: "10.0.0.2",
		},
	}
	for _, r := range rows {
		if _, err := a.repo.InsertActivity(ctx, r); err != nil {
			t.Fatalf("InsertActivity 失败: %v", err)
		}
	}

	// 1. PlayActivity
	resp := a.handleEmbyPlayActivity(nil, &sdk.Request{
		Context: ctx,
		Query:   url.Values{"days": {"3"}, "end_date": {"2027-01-02"}, "data_type": {"time"}},
	})
	if resp.Status != http.StatusOK {
		t.Fatalf("PlayActivity 状态异常: %d", resp.Status)
	}
	var playAct []map[string]any
	if err := json.Unmarshal(resp.Body, &playAct); err != nil {
		t.Fatal(err)
	}
	// Alice + Bob + labels_user = 3
	if len(playAct) != 3 {
		t.Fatalf("期望 3 个用户序列（含 labels_user），实际 %d: %s", len(playAct), string(resp.Body))
	}

	// 2. GetItems（支持传入内部 ID 自动匹配 Emby ID）
	resp = a.handleEmbyUserDateItems(nil, &sdk.Request{
		Context: ctx,
		Params:  map[string]string{"UserID": "11111111111111111111111111111111", "Date": "2027-01-02"},
		Query:   url.Values{},
	})
	var dayDetail struct {
		UserName string           `json:"user_name"`
		Activity []map[string]any `json:"activity"`
	}
	_ = json.Unmarshal(resp.Body, &dayDetail)
	if dayDetail.UserName != "Alice" || len(dayDetail.Activity) != 2 {
		t.Fatalf("GetItems 结果异常: %+v", dayDetail)
	}

	// 3. HourlyReport 跨小时拆分校验（2027-01-02 是周六 weekday=6）
	resp = a.handleEmbyHourlyReport(nil, &sdk.Request{
		Context: ctx,
		Query:   url.Values{"days": {"3"}, "end_date": {"2027-01-02"}, "user_id": {"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
	})
	var hourly map[string]int
	_ = json.Unmarshal(resp.Body, &hourly)
	if len(hourly) != 168 {
		t.Fatalf("HourlyReport 应包含 168 个槽位，实际 %d", len(hourly))
	}
	if hourly["6-22"] != 600 || hourly["6-23"] != 600 {
		t.Fatalf("跨小时拆分错误: 6-22=%d 6-23=%d（期望各 600）", hourly["6-22"], hourly["6-23"])
	}

	// 4. BreakdownReport 白名单防御 SQL 注入
	badResp := a.handleEmbyBreakdownReport(nil, &sdk.Request{
		Context: ctx,
		Params:  map[string]string{"BreakdownType": "ItemType; DROP TABLE PlaybackActivity;--"},
		Query:   url.Values{"days": {"7"}},
	})
	if badResp.Status != http.StatusBadRequest {
		t.Fatalf("非法 BreakdownType 应返回 400，实际 %d", badResp.Status)
	}

	// 5. TvShowsReport 与 MoviesReport
	tvResp := a.handleEmbyTvShowsReport(nil, &sdk.Request{
		Context: ctx,
		Query:   url.Values{"days": {"7"}, "end_date": {"2027-01-02"}},
	})
	var tvItems []BreakdownItem
	_ = json.Unmarshal(tvResp.Body, &tvItems)
	if len(tvItems) != 1 || tvItems[0].Label != "三体" || tvItems[0].Time != 2400 {
		t.Fatalf("TvShowsReport 异常: %+v", tvItems)
	}

	// 6. UserPlaylist 通配符与聚合
	plResp := a.handleEmbyUserPlaylist(nil, &sdk.Request{
		Context: ctx,
		Query:   url.Values{"days": {"7"}, "end_date": {"2027-01-02"}, "filter_name": {"*沙*"}, "aggregate_data": {"true"}},
	})
	var plItems []map[string]any
	_ = json.Unmarshal(plResp.Body, &plItems)
	if len(plItems) != 2 {
		t.Fatalf("UserPlaylist 通配符检索应命中 2 条（Alice 和 Bob），实际 %d", len(plItems))
	}

	// 7. 忽略用户生效
	_ = a.handleEmbyUserManage(nil, &sdk.Request{Context: ctx, Params: map[string]string{"Action": "add", "Id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}})
	uaResp := a.handleEmbyUserActivity(nil, &sdk.Request{Context: ctx, Query: url.Values{"days": {"7"}, "end_date": {"2027-01-02"}}})
	var uaList []map[string]any
	_ = json.Unmarshal(uaResp.Body, &uaList)
	if len(uaList) != 1 || uaList[0]["user_name"] != "Alice" {
		t.Fatalf("忽略 Bob 后应只剩 Alice，实际: %+v", uaList)
	}
}

func TestCustomSQLReadOnlyGuardAndEmbyColumsKey(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	_, _ = a.repo.InsertActivity(ctx, PlaybackActivityRow{
		DateCreated: "2027-01-02 12:00:00.0000000", UserId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ItemId: "101", ItemType: "Movie", ItemName: "盗梦空间", PlaybackMethod: "DirectPlay",
		ClientName: "Infuse", DeviceName: "ATV", PlayDuration: 1000, PauseDuration: 0,
	})

	// 默认只读：SELECT 成功且保留原版 "colums" 拼写并替换 UserId -> UserName
	resp := a.handleEmbyCustomQuery(nil, &sdk.Request{
		Context: ctx,
		Body:    []byte(`{"CustomQueryString":"SELECT UserId, ItemName FROM PlaybackActivity","ReplaceUserId":true}`),
	})
	var raw map[string]any
	_ = json.Unmarshal(resp.Body, &raw)
	cols, _ := raw["colums"].([]any)
	if len(cols) != 2 || cols[0] != "UserName" {
		t.Fatalf("期望 colums=[UserName, ItemName]，实际: %s", string(resp.Body))
	}
	resRows, _ := raw["results"].([]any)
	if len(resRows) != 1 || resRows[0].([]any)[0] != "Alice" {
		t.Fatalf("ReplaceUserId 未正确替换为 Alice: %s", string(resp.Body))
	}

	// 只读模式下 DELETE 必须被拦截，数据库记录毫发无损
	delRes := a.repo.RunCustomQuery(ctx, "DELETE FROM PlaybackActivity", false)
	if delRes.Message == "" || !strings.Contains(delRes.Message, "只读模式") {
		t.Fatalf("只读模式下 DELETE 应被拒绝，实际: %+v", delRes)
	}
	// 尝试用 CTE / 多语句绕过只读：SQLite query_only 连接同样会拦截
	bypassRes := a.repo.RunCustomQuery(ctx, "SELECT 1; DELETE FROM PlaybackActivity;", false)
	_ = bypassRes
	cnt, _ := a.repo.CountActivities(ctx)
	if cnt != 1 {
		t.Fatalf("只读模式下数据被篡改！剩余行数 %d", cnt)
	}

	// 显式开启写入权限后允许 DELETE
	okDel := a.repo.RunCustomQuery(ctx, "DELETE FROM PlaybackActivity", true)
	if !strings.Contains(okDel.Message, "1") {
		t.Fatalf("开启写入后 DELETE 应返回受影响行数 1，实际: %+v", okDel)
	}
	cnt, _ = a.repo.CountActivities(ctx)
	if cnt != 0 {
		t.Fatalf("DELETE 后应剩 0 行，实际 %d", cnt)
	}
}

func TestBackupTSVPathTraversalAndLegacyJSONLImport(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	_, _ = a.repo.InsertActivity(ctx, PlaybackActivityRow{
		DateCreated: "2027-01-02 12:00:00.0000000", UserId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ItemId: "101", ItemType: "Movie", ItemName: "黑客帝国", PlaybackMethod: "DirectPlay",
		ClientName: "Infuse", DeviceName: "ATV", PlayDuration: 1200, PauseDuration: 60, RemoteAddress: "10.0.0.9",
	})

	// 1. 生成备份文件
	_, fname, err := a.saveBackupFile(ctx, nil)
	if err != nil {
		t.Fatalf("saveBackupFile 失败: %v", err)
	}

	// 2. 路径穿越拦截
	bad := a.handleEmbyLoadBackup(nil, &sdk.Request{Context: ctx, Query: url.Values{"backupfile": {"../../etc/passwd"}}})
	if bad.Status != http.StatusBadRequest {
		t.Fatalf("路径穿越应返回 400，实际 %d", bad.Status)
	}

	// 3. 重复加载同一备份应去重（导入 0 条）
	dup := a.handleEmbyLoadBackup(nil, &sdk.Request{Context: ctx, Query: url.Values{"backupfile": {fname}}})
	if dup.Status != http.StatusOK || !strings.Contains(string(dup.Body), "loaded 0") {
		t.Fatalf("重复导入应跳过重复项，实际: %s", string(dup.Body))
	}

	// 4. 清空后再加载备份应恢复 1 条
	_, _ = a.repo.db.Exec(`DELETE FROM PlaybackActivity`)
	restored := a.handleEmbyLoadBackup(nil, &sdk.Request{Context: ctx, Query: url.Values{"backupfile": {fname}}})
	if restored.Status != http.StatusOK || !strings.Contains(string(restored.Body), "loaded 1") {
		t.Fatalf("恢复备份失败: %s", string(restored.Body))
	}

	// 5. 导入旧版 playback-history 的 history.jsonl
	sn, en := 2, 5
	jsonl := `{"op":"put","record":{"id":"r1","userId":"11111111111111111111111111111111","userName":"Alice","itemId":"301","itemName":"古筝行动","itemType":"Episode","seriesId":"50","seriesName":"三体","seasonNumber":2,"episodeNumber":5,"startedAt":"2027-01-01T12:00:00Z","lastEventAt":"2027-01-01T12:30:00Z","deviceName":"iPhone","client":"SenPlayer","playMethod":"DirectPlay"}}` + "\n"
	_ = sn
	_ = en
	imp := a.handleImportLegacyJSONL(nil, &sdk.Request{Context: ctx, Body: []byte(jsonl)})
	if imp.Status != http.StatusOK || !strings.Contains(string(imp.Body), `"imported":1`) {
		t.Fatalf("导入 history.jsonl 失败: %s", string(imp.Body))
	}
	// 验证导入后的 Episode 名称自动转为 Emby 格式，且 UserId 已归一为 EmbyID
	var gotName, gotUID string
	var gotDur int
	if err := a.repo.db.QueryRow(`SELECT ItemName, UserId, PlayDuration FROM PlaybackActivity WHERE ItemId = '301'`).Scan(&gotName, &gotUID, &gotDur); err != nil {
		t.Fatalf("查询导入记录失败: %v", err)
	}
	if gotName != "三体 - s02e05 - 古筝行动" || gotUID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || gotDur != 1800 {
		t.Fatalf("导入后字段异常: name=%q uid=%q dur=%d", gotName, gotUID, gotDur)
	}
}

func TestEmbeddedWebAssetsAndTraversalDefense(t *testing.T) {
	a := newTestApp(t)
	page := a.handlePage(nil, &sdk.Request{Path: "/playback-reporting"})
	if page.Status != http.StatusOK || !strings.Contains(string(page.Body), "播放历史统计") {
		t.Fatalf("页面加载异常: status=%d", page.Status)
	}
	for _, f := range []string{"theme.js", "styles.css", "app.js", "chart.min.js"} {
		resp := a.handleAsset(nil, &sdk.Request{Path: "/playback-reporting/assets/" + f})
		if resp.Status != http.StatusOK || len(resp.Body) == 0 {
			t.Fatalf("静态资源 %s 加载失败: status=%d len=%d", f, resp.Status, len(resp.Body))
		}
	}
	bad := a.handleAsset(nil, &sdk.Request{Path: "/playback-reporting/assets/../../main.go"})
	if bad.Status != http.StatusNotFound {
		t.Fatalf("路径穿越应返回 404，实际 %d", bad.Status)
	}
}
