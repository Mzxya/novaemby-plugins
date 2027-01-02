package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

type mockRoundTrip func(*http.Request) (*http.Response, error)

func (f mockRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeTestPosterImage(w, h int, c color.RGBA) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestResolveRankPeriod(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// 2027-01-04 为周一 09:00
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, loc)

	y := resolveRankPeriod("yesterday", now)
	if y.Start.Format("2006-01-02 15:04") != "2027-01-03 00:00" || y.End.Format("2006-01-02 15:04") != "2027-01-04 00:00" {
		t.Fatalf("yesterday 区间异常: %s ~ %s", y.Start, y.End)
	}
	if y.Headline != "每 日 播 放 榜" {
		t.Fatalf("yesterday 标题异常: %s", y.Headline)
	}

	lw := resolveRankPeriod("last_week", now)
	if lw.Start.Format("2006-01-02") != "2026-12-28" || lw.End.Format("2006-01-02") != "2027-01-04" || lw.Headline != "每 周 播 放 榜" {
		t.Fatalf("last_week 异常: %s ~ %s (%s)", lw.Start, lw.End, lw.Headline)
	}

	lm := resolveRankPeriod("last_month", now)
	if lm.Start.Format("2006-01-02") != "2026-12-01" || lm.End.Format("2006-01-02") != "2027-01-01" || lm.Headline != "每 月 播 放 榜" {
		t.Fatalf("last_month 异常: %s ~ %s (%s)", lm.Start, lm.End, lm.Headline)
	}
}

func TestLeaderboardAggregationSeriesRollupAndDedupUsers(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	dir := t.TempDir()
	repo, err := OpenRepo(filepath.Join(dir, "test.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	now := time.Date(2027, 1, 2, 9, 0, 0, 0, loc)
	repo.nowFunc = func() time.Time { return now }

	ctx := context.Background()
	// 昨日（2027-01-01）插入：
	// - 电影 100（震耳欲聋）：u1 看 2 次、u2 看 1 次 => 2人 · 3次
	// - 剧集 200（奔跑吧）：ep201 & ep202 均归属 SeriesID=200，u1 连看 2 集、u2 看 1 集 => 归并后应为 2人（不能重复算成 3人！）· 3集
	// - 忽略用户 u_ignored 不应计入
	// - 今日（2027-01-02）记录不应进入 yesterday 区间
	repo.UpsertItemSeries(ctx, "201", "200", "奔跑吧")
	repo.UpsertItemSeries(ctx, "202", "200", "奔跑吧")
	_ = repo.ManageIgnoredUser(ctx, "add", "u_ignored")

	rows := []PlaybackActivityRow{
		{DateCreated: "2027-01-01 10:00:00.0000000", UserId: "u1", ItemId: "100", ItemType: "Movie", ItemName: "震耳欲聋", PlayDuration: 3600, PauseDuration: 0},
		{DateCreated: "2027-01-01 12:00:00.0000000", UserId: "u1", ItemId: "100", ItemType: "Movie", ItemName: "震耳欲聋", PlayDuration: 1800, PauseDuration: 0},
		{DateCreated: "2027-01-01 14:00:00.0000000", UserId: "u2", ItemId: "100", ItemType: "Movie", ItemName: "震耳欲聋", PlayDuration: 3600, PauseDuration: 0},
		{DateCreated: "2027-01-01 15:00:00.0000000", UserId: "u1", ItemId: "201", ItemType: "Episode", ItemName: "奔跑吧 - s01e01 - 第1集", PlayDuration: 2400, PauseDuration: 0},
		{DateCreated: "2027-01-01 16:00:00.0000000", UserId: "u1", ItemId: "202", ItemType: "Episode", ItemName: "奔跑吧 - s01e02 - 第2集", PlayDuration: 2400, PauseDuration: 0},
		{DateCreated: "2027-01-01 17:00:00.0000000", UserId: "u2", ItemId: "201", ItemType: "Episode", ItemName: "奔跑吧 - s01e01 - 第1集", PlayDuration: 2400, PauseDuration: 0},
		{DateCreated: "2027-01-01 18:00:00.0000000", UserId: "u_ignored", ItemId: "100", ItemType: "Movie", ItemName: "震耳欲聋", PlayDuration: 9999, PauseDuration: 0},
		{DateCreated: "2027-01-02 01:00:00.0000000", UserId: "u3", ItemId: "101", ItemType: "Movie", ItemName: "今日新片", PlayDuration: 3600, PauseDuration: 0},
	}
	for _, r := range rows {
		if _, err := repo.InsertActivity(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	a := &app{repo: repo, users: newUserCache(), zone: loc, dataDir: dir, serverName: "NovaEmby"}
	board, err := a.buildLeaderboard(ctx, nil, defaultRankNotifySettings(), now)
	if err != nil {
		t.Fatalf("buildLeaderboard 失败: %v", err)
	}
	if board.TotalUsers != 2 || board.TotalPlays != 6 {
		t.Fatalf("全服汇总异常: users=%d plays=%d (期望 2, 6)", board.TotalUsers, board.TotalPlays)
	}
	if len(board.Movies) != 1 || board.Movies[0].Title != "震耳欲聋" || board.Movies[0].Users != 2 || board.Movies[0].Plays != 3 {
		t.Fatalf("电影榜异常: %+v", board.Movies)
	}
	if len(board.Shows) != 1 || board.Shows[0].ItemID != "200" || board.Shows[0].Title != "奔跑吧" || board.Shows[0].Users != 2 || board.Shows[0].Plays != 3 {
		t.Fatalf("剧集归并去重异常: %+v", board.Shows)
	}

	// 文案生成与 HTML 转义校验
	board.Movies[0].Title = "电影 <Test & Demo>"
	cfg := defaultRankNotifySettings()
	cfg.IncludeTopUsers = true
	cfg.MaskUserNames = true
	htmlCap, plainTitle, plainBody := buildRankCaptions(board, cfg)
	if !strings.Contains(htmlCap, "&lt;Test &amp; Demo&gt;") {
		t.Fatalf("HTML 文案未正确转义特殊字符: %s", htmlCap)
	}
	if !strings.Contains(plainTitle, "昨日播放排行榜（01-01）") || !strings.Contains(plainBody, "奔跑吧 — 2人观看 · 3集") || !strings.Contains(plainBody, "观影达人") {
		t.Fatalf("纯文本榜单内容异常: title=%s body=%s", plainTitle, plainBody)
	}
}

func TestStyle10PosterRenderingAndNonRepeatingPalette(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	dir := t.TempDir()
	repo, err := OpenRepo(filepath.Join(dir, "test.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	a := &app{repo: repo, users: newUserCache(), zone: loc, dataDir: dir, serverName: "NovaEmby"}
	ctx := context.Background()

	// 连续 20 次每日随机选色，绝不与前一天重复
	prev := -1
	for i := 0; i < 20; i++ {
		idx, _ := a.pickRankPalette(ctx, -1, true)
		if idx == prev {
			t.Fatalf("第 %d 次随机选色与上次重复: %d", i, idx)
		}
		prev = idx
	}

	// 1. 完整双榜 + 真实海报 + 缺图占位混合渲染
	demo := buildDemoLeaderboard(defaultRankNotifySettings(), time.Date(2027, 1, 2, 9, 0, 0, 0, loc))
	demo.Movies[0].Poster = makeTestPosterImage(400, 600, color.RGBA{R: 180, G: 90, B: 40, A: 255})
	demo.Shows[0].Poster = makeTestPosterImage(400, 600, color.RGBA{R: 40, G: 130, B: 190, A: 255})
	// 其余条目 Poster=nil，验证渐变占位海报无崩溃
	jpegBytes, err := a.renderBoardPoster(demo, defaultRankNotifySettings(), rankPalettes[0])
	if err != nil {
		t.Fatalf("渲染双榜海报失败: %v", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpegBytes))
	if err != nil || cfg.Width != 1080 || cfg.Height != 1350 {
		t.Fatalf("海报尺寸异常: %dx%d err=%v", cfg.Width, cfg.Height, err)
	}

	// 2. 边界情况：仅有 2 部电影、0 部剧集、自定义中文刊头
	onlyMovies := &rankBoard{
		Period:      demo.Period,
		TotalUsers:  5,
		TotalPlays:  7,
		TotalDurSec: 36000,
		Movies:      demo.Movies[:2],
		Shows:       nil,
	}
	customCfg := defaultRankNotifySettings()
	customCfg.Masthead = "我的家庭影院 · 每日热榜"
	jpegBytes2, err := a.renderBoardPoster(onlyMovies, customCfg, rankPalettes[3])
	if err != nil {
		t.Fatalf("单榜缺剧集渲染失败: %v", err)
	}
	cfg2, err := jpeg.DecodeConfig(bytes.NewReader(jpegBytes2))
	if err != nil || cfg2.Width != 1080 || cfg2.Height != 1350 {
		t.Fatalf("单榜海报尺寸异常: %dx%d err=%v", cfg2.Width, cfg2.Height, err)
	}
}

func TestSendRankTelegramDirectReuseFileIDAndAutoSplit(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	dir := t.TempDir()
	repo, err := OpenRepo(filepath.Join(dir, "test.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	type callRec struct {
		method    string
		multipart bool
		chatID    string
		topicID   string
		photoVal  string
		caption   string
		text      string
	}
	var calls []callRec

	mockClient := &http.Client{Transport: mockRoundTrip(func(req *http.Request) (*http.Response, error) {
		parts := strings.Split(req.URL.Path, "/")
		method := parts[len(parts)-1]
		ct := req.Header.Get("Content-Type")
		rec := callRec{method: method}
		if strings.HasPrefix(ct, "multipart/form-data") {
			rec.multipart = true
			_, params, _ := mime.ParseMediaType(ct)
			mr := multipart.NewReader(req.Body, params["boundary"])
			form, err := mr.ReadForm(10 << 20)
			if err == nil {
				if v := form.Value["chat_id"]; len(v) > 0 {
					rec.chatID = v[0]
				}
				if v := form.Value["message_thread_id"]; len(v) > 0 {
					rec.topicID = v[0]
				}
				if v := form.Value["caption"]; len(v) > 0 {
					rec.caption = v[0]
				}
			}
		} else {
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			rec.chatID, _ = body["chat_id"].(string)
			if tid, ok := body["message_thread_id"].(float64); ok {
				rec.topicID = strings.TrimSuffix(strings.TrimSuffix(json.Number(string(rune('0'+int(tid)))).String(), ".0"), "")
				if tid == 77 {
					rec.topicID = "77"
				}
			}
			rec.photoVal, _ = body["photo"].(string)
			rec.caption, _ = body["caption"].(string)
			rec.text, _ = body["text"].(string)
		}
		calls = append(calls, rec)
		respJSON := `{"ok":true,"result":{"message_id":1,"photo":[{"file_id":"FID_SMALL"},{"file_id":"FID_LARGE"}]}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respJSON)),
			Request:    req,
		}, nil
	})}

	a := &app{repo: repo, users: newUserCache(), zone: loc, dataDir: dir, serverName: "NovaEmby", httpClient: mockClient}
	board := buildDemoLeaderboard(defaultRankNotifySettings(), time.Date(2027, 1, 2, 9, 0, 0, 0, loc))

	// 1. 多群直推 + Topic ID：第 1 群 multipart 上传，第 2 群复用 file_id="FID_LARGE"
	cfg := defaultRankNotifySettings()
	cfg.TGBotToken = "123456:ABCDEF123456"
	cfg.TGChatIDs = "-100111, -100222"
	cfg.TGTopicID = 77
	htmlCap, plainTitle, _ := buildRankCaptions(board, cfg)

	sent, err := a.sendRankTelegramDirect(context.Background(), cfg, []byte{0xFF, 0xD8, 0xFF, 0xE0}, htmlCap, plainTitle, board)
	if err != nil || sent != 2 {
		t.Fatalf("多群直推失败: sent=%d err=%v", sent, err)
	}
	if len(calls) != 2 || !calls[0].multipart || calls[0].topicID != "77" || calls[1].multipart || calls[1].photoVal != "FID_LARGE" {
		t.Fatalf("file_id 复用或 Topic 参数异常: %+v", calls)
	}

	// 2. 超 1024 字文案：应自动拆为 sendPhoto（概览）+ sendMessage（完整榜单）
	calls = nil
	cfg.TGChatIDs = "-100333"
	longHTML := htmlCap + "\n" + strings.Repeat("🎬 超长影片排行条目用于触发1024字自动拆条测试 — 8人观看 · 12次 · 18.4小时\n", 30)
	sent, err = a.sendRankTelegramDirect(context.Background(), cfg, []byte{0xFF, 0xD8, 0xFF, 0xE0}, longHTML, plainTitle, board)
	if err != nil || sent != 1 || len(calls) < 2 {
		t.Fatalf("超长文案应拆条发送: sent=%d calls=%d err=%v", sent, len(calls), err)
	}
	if calls[0].method != "sendPhoto" || calls[1].method != "sendMessage" || !strings.Contains(calls[0].caption, "完整榜单见下条") {
		t.Fatalf("拆条行为异常: %+v", calls)
	}
}

func TestRankNotifySettingsTokenMaskingAndPreviewAPI(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	dir := t.TempDir()
	repo, err := OpenRepo(filepath.Join(dir, "test.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	a := &app{repo: repo, users: newUserCache(), zone: loc, dataDir: dir, serverName: "NovaEmby", version: "1.1.0"}

	// PUT 保存 Token
	putBody := `{"rankNotify":{"mode":"telegram","period":"yesterday","topN":5,"tgBotToken":"987654321:SECRETTOKEN9999","tgChatIds":"-100999","tgTopicId":12}}`
	resp := a.handleUpdateSettings(nil, &sdk.Request{Context: context.Background(), Body: []byte(putBody)})
	if resp.Status != http.StatusOK {
		t.Fatalf("PUT settings 失败: %d %s", resp.Status, string(resp.Body))
	}
	if strings.Contains(string(resp.Body), "SECRETTOKEN9999") {
		t.Fatalf("GET/PUT 响应不应泄露明文 Bot Token: %s", string(resp.Body))
	}
	var got struct {
		UI PluginUISettings `json:"ui"`
	}
	if err := json.Unmarshal(resp.Body, &got); err != nil {
		t.Fatal(err)
	}
	if !got.UI.RankNotify.TGBotTokenSet || got.UI.RankNotify.TGBotToken != "" {
		t.Fatalf("Token 脱敏字段异常: %+v", got.UI.RankNotify)
	}

	// 再次 PUT 不传 Token 应保留已有 Token
	putBody2 := `{"rankNotify":{"mode":"telegram","period":"last_7d","topN":8,"tgChatIds":"-100999"}}`
	resp2 := a.handleUpdateSettings(nil, &sdk.Request{Context: context.Background(), Body: []byte(putBody2)})
	if resp2.Status != http.StatusOK {
		t.Fatalf("第二次 PUT 失败: %d", resp2.Status)
	}
	saved := repo.LoadUISettings(context.Background())
	if saved.RankNotify.TGBotToken != "987654321:SECRETTOKEN9999" || saved.RankNotify.Period != "last_7d" || saved.RankNotify.TopN != 8 {
		t.Fatalf("未传 Token 时应保留旧值并更新其余字段: %+v", saved.RankNotify)
	}

	// 预览 API（空库自动切示例数据，返回合法 JPEG data URL）
	prevResp := a.handleRankNotifyPreview(nil, &sdk.Request{Context: context.Background(), Body: []byte(`{"allowDemo":true}`)})
	if prevResp.Status != http.StatusOK {
		t.Fatalf("preview API 失败: %d %s", prevResp.Status, string(prevResp.Body))
	}
	var prevOut struct {
		ImageDataURL string `json:"imageDataUrl"`
		IsDemo       bool   `json:"isDemo"`
		PaletteName  string `json:"paletteName"`
		PlainTitle   string `json:"plainTitle"`
	}
	if err := json.Unmarshal(prevResp.Body, &prevOut); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(prevOut.ImageDataURL, "data:image/jpeg;base64,") || !prevOut.IsDemo || prevOut.PaletteName == "" || prevOut.PlainTitle == "" {
		t.Fatalf("preview 返回内容异常: demo=%v pal=%s title=%s", prevOut.IsDemo, prevOut.PaletteName, prevOut.PlainTitle)
	}
}
