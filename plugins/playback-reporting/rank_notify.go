package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const (
	rankTGCaptionLimit = 1024
	rankTGTextLimit    = 4096
	rankMaxChats       = 10
	rankKVPaletteKey   = "last_rank_palette_idx"
)

type rankPeriodInfo struct {
	Start         time.Time
	End           time.Time
	TitlePrefix   string // 如 "昨日播放排行榜（01-01）"
	Headline      string // 如 "每 日 播 放 榜"
	SummaryPrefix string // 如 "昨日"
	IssueTag      string // 如 "ISSUE 01.02"
	PeriodLabel   string // 如 "昨日（01-01 00:00 ~ 23:59）"
}

func resolveRankPeriod(period string, now time.Time) rankPeriodInfo {
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	issue := "ISSUE " + now.Format("01.02")

	switch strings.ToLower(strings.TrimSpace(period)) {
	case "last_24h":
		start := now.Add(-24 * time.Hour)
		return rankPeriodInfo{
			Start:         start,
			End:           now,
			TitlePrefix:   fmt.Sprintf("近 24 小时播放排行榜（%s）", now.Format("01-02")),
			Headline:      "每 日 播 放 榜",
			SummaryPrefix: "近24小时",
			IssueTag:      issue,
			PeriodLabel:   fmt.Sprintf("近 24 小时（%s ~ %s）", start.Format("01-02 15:04"), now.Format("01-02 15:04")),
		}
	case "last_week":
		// 上周自然周（周一 00:00 至 本周一 00:00）
		wd := int(todayStart.Weekday())
		if wd == 0 {
			wd = 7
		}
		thisMon := todayStart.AddDate(0, 0, -(wd - 1))
		lastMon := thisMon.AddDate(0, 0, -7)
		lastSun := thisMon.AddDate(0, 0, -1)
		span := fmt.Sprintf("%s ~ %s", lastMon.Format("01-02"), lastSun.Format("01-02"))
		return rankPeriodInfo{
			Start:         lastMon,
			End:           thisMon,
			TitlePrefix:   fmt.Sprintf("上周播放排行榜（%s）", span),
			Headline:      "每 周 播 放 榜",
			SummaryPrefix: "上周",
			IssueTag:      issue,
			PeriodLabel:   fmt.Sprintf("上周（%s）", span),
		}
	case "last_7d":
		start := todayStart.AddDate(0, 0, -7)
		endDisp := todayStart.AddDate(0, 0, -1)
		span := fmt.Sprintf("%s ~ %s", start.Format("01-02"), endDisp.Format("01-02"))
		return rankPeriodInfo{
			Start:         start,
			End:           todayStart,
			TitlePrefix:   fmt.Sprintf("近 7 天播放排行榜（%s）", span),
			Headline:      "每 周 播 放 榜",
			SummaryPrefix: "近7天",
			IssueTag:      issue,
			PeriodLabel:   fmt.Sprintf("近 7 天（%s）", span),
		}
	case "last_month":
		thisFirst := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		lastFirst := thisFirst.AddDate(0, -1, 0)
		ym := lastFirst.Format("2006-01")
		return rankPeriodInfo{
			Start:         lastFirst,
			End:           thisFirst,
			TitlePrefix:   fmt.Sprintf("上月播放排行榜（%s）", ym),
			Headline:      "每 月 播 放 榜",
			SummaryPrefix: "上月",
			IssueTag:      "ISSUE " + lastFirst.Format("06.01"),
			PeriodLabel:   fmt.Sprintf("上月（%s）", ym),
		}
	case "last_30d":
		start := todayStart.AddDate(0, 0, -30)
		endDisp := todayStart.AddDate(0, 0, -1)
		span := fmt.Sprintf("%s ~ %s", start.Format("01-02"), endDisp.Format("01-02"))
		return rankPeriodInfo{
			Start:         start,
			End:           todayStart,
			TitlePrefix:   fmt.Sprintf("近 30 天播放排行榜（%s）", span),
			Headline:      "每 月 播 放 榜",
			SummaryPrefix: "近30天",
			IssueTag:      issue,
			PeriodLabel:   fmt.Sprintf("近 30 天（%s）", span),
		}
	default: // yesterday
		start := todayStart.AddDate(0, 0, -1)
		dayStr := start.Format("01-02")
		return rankPeriodInfo{
			Start:         start,
			End:           todayStart,
			TitlePrefix:   fmt.Sprintf("昨日播放排行榜（%s）", dayStr),
			Headline:      "每 日 播 放 榜",
			SummaryPrefix: "昨日",
			IssueTag:      issue,
			PeriodLabel:   fmt.Sprintf("昨日自然日（%s 00:00 ~ 23:59）", dayStr),
		}
	}
}

type rankItemStat struct {
	ItemID      string
	Title       string
	Users       int
	Plays       int
	DurationSec int
	Unit        string // "次" / "集"
	Poster      image.Image
}

type rankUserStat struct {
	UserID      string
	UserName    string
	Plays       int
	DurationSec int
}

type rankBoard struct {
	Period      rankPeriodInfo
	TotalUsers  int
	TotalPlays  int
	TotalDurSec int
	Movies      []rankItemStat
	Shows       []rankItemStat
	TopUsers    []rankUserStat
	IsDemo      bool
}

func (a *app) buildLeaderboard(ctx context.Context, h *sdk.Host, cfg RankNotifySettings, now time.Time) (*rankBoard, error) {
	cfg.normalize()
	p := resolveRankPeriod(cfg.Period, now)
	rows, err := a.repo.QueryLeaderboardRows(ctx, p.Start, p.End, a.effectiveIgnoreShorter(h))
	if err != nil {
		return nil, err
	}

	board := &rankBoard{Period: p}
	if len(rows) == 0 {
		return board, nil
	}

	type agg struct {
		itemID string
		title  string
		unit   string
		users  map[string]struct{}
		plays  int
		durSec int
	}
	movieAgg := map[string]*agg{}
	showAgg := map[string]*agg{}
	totalUsers := map[string]struct{}{}
	userAgg := map[string]*rankUserStat{}

	// 缓存缺失 SeriesID 的单集回查结果，避免重复 RPC
	resolvedSeries := map[string][2]string{}

	for _, row := range rows {
		uid := normalizeUUIDKey(row.UserID)
		if uid == "" {
			uid = strings.TrimSpace(row.UserID)
		}
		if uid != "" {
			totalUsers[uid] = struct{}{}
		}
		board.TotalPlays += row.PlayCount
		board.TotalDurSec += row.DurationSec

		if uid != "" {
			ua := userAgg[uid]
			if ua == nil {
				ua = &rankUserStat{UserID: uid}
				userAgg[uid] = ua
			}
			ua.Plays += row.PlayCount
			ua.DurationSec += row.DurationSec
		}

		switch {
		case strings.EqualFold(row.ItemType, "Movie"):
			key := strings.TrimSpace(row.ItemID)
			title := strings.TrimSpace(row.ItemName)
			if title == "" {
				title = "未知影片"
			}
			if key == "" {
				key = "name:" + title
			}
			cur := movieAgg[key]
			if cur == nil {
				cur = &agg{itemID: strings.TrimSpace(row.ItemID), title: title, unit: "次", users: map[string]struct{}{}}
				movieAgg[key] = cur
			}
			if uid != "" {
				cur.users[uid] = struct{}{}
			}
			cur.plays += row.PlayCount
			cur.durSec += row.DurationSec

		case strings.EqualFold(row.ItemType, "Episode") || strings.EqualFold(row.ItemType, "Series"):
			sid := strings.TrimSpace(row.SeriesID)
			sname := strings.TrimSpace(row.SeriesName)
			if strings.EqualFold(row.ItemType, "Series") && sid == "" {
				sid = strings.TrimSpace(row.ItemID)
				if sname == "" {
					sname = strings.TrimSpace(row.ItemName)
				}
			}
			if sid == "" && row.ItemID != "" {
				if cached, ok := resolvedSeries[row.ItemID]; ok {
					sid, sname = cached[0], cached[1]
				} else {
					if h != nil {
						if it, ierr := h.Item(ctx, row.ItemID); ierr == nil && it != nil && it.SeriesID != "" {
							sid = it.SeriesID
							sname = strings.TrimSpace(it.SeriesName)
							a.repo.UpsertItemSeries(ctx, row.ItemID, sid, sname)
						}
					}
					resolvedSeries[row.ItemID] = [2]string{sid, sname}
				}
			}
			if sname == "" {
				sname = extractSeriesNameFromItem(row.ItemName)
			}
			if sname == "" {
				sname = "未知剧集"
			}
			key := sid
			if key == "" {
				key = "name:" + sname
			}
			cur := showAgg[key]
			if cur == nil {
				cur = &agg{itemID: sid, title: sname, unit: "集", users: map[string]struct{}{}}
				showAgg[key] = cur
			}
			if cur.itemID == "" && sid != "" {
				cur.itemID = sid
			}
			if uid != "" {
				cur.users[uid] = struct{}{}
			}
			cur.plays += row.PlayCount
			cur.durSec += row.DurationSec
		}
	}

	board.TotalUsers = len(totalUsers)

	rankSlice := func(m map[string]*agg) []rankItemStat {
		out := make([]rankItemStat, 0, len(m))
		for _, v := range m {
			u := len(v.users)
			if u == 0 && v.plays > 0 {
				u = 1
			}
			out = append(out, rankItemStat{
				ItemID:      v.itemID,
				Title:       v.title,
				Users:       u,
				Plays:       v.plays,
				DurationSec: v.durSec,
				Unit:        v.unit,
			})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Users != out[j].Users {
				return out[i].Users > out[j].Users
			}
			if out[i].Plays != out[j].Plays {
				return out[i].Plays > out[j].Plays
			}
			if out[i].DurationSec != out[j].DurationSec {
				return out[i].DurationSec > out[j].DurationSec
			}
			return out[i].Title < out[j].Title
		})
		if len(out) > cfg.TopN {
			out = out[:cfg.TopN]
		}
		return out
	}

	board.Movies = rankSlice(movieAgg)
	board.Shows = rankSlice(showAgg)

	// 观影达人 Top 3
	if len(userAgg) > 0 {
		if h != nil {
			_, _ = a.users.ensure(ctx, h)
		}
		users := make([]rankUserStat, 0, len(userAgg))
		for _, u := range userAgg {
			name := u.UserID
			if a.users != nil {
				if info, ok := a.users.lookup(ctx, h, u.UserID); ok && strings.TrimSpace(info.Name) != "" {
					name = strings.TrimSpace(info.Name)
				}
			}
			if name == "" {
				name = "未知观众"
			}
			u.UserName = name
			users = append(users, *u)
		}
		sort.Slice(users, func(i, j int) bool {
			if users[i].DurationSec != users[j].DurationSec {
				return users[i].DurationSec > users[j].DurationSec
			}
			if users[i].Plays != users[j].Plays {
				return users[i].Plays > users[j].Plays
			}
			return users[i].UserName < users[j].UserName
		})
		if len(users) > 3 {
			users = users[:3]
		}
		board.TopUsers = users
	}

	return board, nil
}

func extractSeriesNameFromItem(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, " - "); idx > 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

func buildDemoLeaderboard(cfg RankNotifySettings, now time.Time) *rankBoard {
	cfg.normalize()
	p := resolveRankPeriod(cfg.Period, now)
	movies := []rankItemStat{
		{Title: "星际穿越", Users: 8, Plays: 12, DurationSec: 18*3600 + 24*60, Unit: "次"},
		{Title: "沙丘 2", Users: 6, Plays: 9, DurationSec: 14*3600 + 12*60, Unit: "次"},
		{Title: "盗梦空间", Users: 4, Plays: 6, DurationSec: 9*3600 + 30*60, Unit: "次"},
		{Title: "奥本海默", Users: 3, Plays: 5, DurationSec: 7*3600 + 48*60, Unit: "次"},
		{Title: "银翼杀手 2049", Users: 3, Plays: 4, DurationSec: 6*3600 + 12*60, Unit: "次"},
	}
	shows := []rankItemStat{
		{Title: "三体", Users: 9, Plays: 24, DurationSec: 19*3600 + 36*60, Unit: "集"},
		{Title: "繁花", Users: 7, Plays: 19, DurationSec: 13*3600 + 30*60, Unit: "集"},
		{Title: "漫长的季节", Users: 5, Plays: 14, DurationSec: 10*3600 + 12*60, Unit: "集"},
		{Title: "幕府将军", Users: 4, Plays: 10, DurationSec: 7*3600 + 36*60, Unit: "集"},
		{Title: "怪奇物语", Users: 3, Plays: 8, DurationSec: 5*3600 + 24*60, Unit: "集"},
	}
	if cfg.TopN < len(movies) {
		movies = movies[:cfg.TopN]
	}
	if cfg.TopN < len(shows) {
		shows = shows[:cfg.TopN]
	}
	return &rankBoard{
		Period:      p,
		TotalUsers:  18,
		TotalPlays:  46,
		TotalDurSec: 32*3600 + 30*60,
		Movies:      movies,
		Shows:       shows,
		TopUsers: []rankUserStat{
			{UserName: "Alice", Plays: 12, DurationSec: 9*3600 + 12*60},
			{UserName: "张三", Plays: 9, DurationSec: 6*3600 + 48*60},
			{UserName: "Bob", Plays: 7, DurationSec: 4*3600 + 30*60},
		},
		IsDemo: true,
	}
}

// fetchBoardPosters 通过宿主 host.item.image 拉取前 5 电影 + 前 5 剧集海报（冠军 600px，其余 320px，最多 4 并发）。
func (a *app) fetchBoardPosters(ctx context.Context, h *sdk.Host, board *rankBoard) {
	if h == nil || board == nil {
		return
	}
	type task struct {
		dst      *rankItemStat
		maxWidth int
	}
	tasks := make([]task, 0, 10)
	for i := 0; i < len(board.Movies) && i < 5; i++ {
		if board.Movies[i].ItemID == "" {
			continue
		}
		mw := 320
		if i == 0 {
			mw = 600
		}
		tasks = append(tasks, task{dst: &board.Movies[i], maxWidth: mw})
	}
	for i := 0; i < len(board.Shows) && i < 5; i++ {
		if board.Shows[i].ItemID == "" {
			continue
		}
		mw := 320
		if i == 0 {
			mw = 600
		}
		tasks = append(tasks, task{dst: &board.Shows[i], maxWidth: mw})
	}
	if len(tasks) == 0 {
		return
	}

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, tk := range tasks {
		tk := tk
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			res, err := h.ItemImage(ctx, sdk.ItemImageRequest{
				ItemID:   tk.dst.ItemID,
				Type:     "Primary",
				MaxWidth: tk.maxWidth,
			})
			if err != nil || res == nil || res.DataBase64 == "" {
				return
			}
			raw, err := base64.StdEncoding.DecodeString(res.DataBase64)
			if err != nil || len(raw) == 0 {
				return
			}
			img, _, err := image.Decode(bytes.NewReader(raw))
			if err != nil {
				return
			}
			tk.dst.Poster = img
		}()
	}
	wg.Wait()
}

// pickRankPalette 随机选择一套深色配色；ensureDifferent 为 true 时绝不与上次相同。
func (a *app) pickRankPalette(ctx context.Context, explicitIdx int, persist bool) (int, rankPalette) {
	n := len(rankPalettes)
	if explicitIdx >= 0 && explicitIdx < n {
		if persist && a.repo != nil {
			_ = a.repo.SetKV(ctx, rankKVPaletteKey, strconv.Itoa(explicitIdx))
		}
		return explicitIdx, rankPalettes[explicitIdx]
	}

	lastIdx := -1
	if a.repo != nil {
		if raw, ok, _ := a.repo.GetKV(ctx, rankKVPaletteKey); ok {
			if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v >= 0 && v < n {
				lastIdx = v
			}
		}
	}

	idx := cryptoRandInt(n)
	if n > 1 && idx == lastIdx {
		idx = (idx + 1 + cryptoRandInt(n-1)) % n
	}
	if persist && a.repo != nil {
		_ = a.repo.SetKV(ctx, rankKVPaletteKey, strconv.Itoa(idx))
	}
	return idx, rankPalettes[idx]
}

func cryptoRandInt(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return int(time.Now().UnixNano() % int64(n))
	}
	return int(v.Int64())
}

func (a *app) renderBoardPoster(board *rankBoard, cfg RankNotifySettings, pal rankPalette) ([]byte, error) {
	masthead := strings.TrimSpace(cfg.Masthead)
	if masthead == "" {
		srv := strings.TrimSpace(a.serverName)
		if srv == "" {
			srv = "NOVAEMBY"
		}
		if isASCII(srv) {
			masthead = strings.ToUpper(srv) + "  MAGAZINE"
		} else {
			masthead = srv + "  ·  观影杂志"
		}
	}
	fullMasthead := masthead + "  ·  " + board.Period.IssueTag

	hours := float64(board.TotalDurSec) / 3600.0
	summary := fmt.Sprintf("%s %d 位观众 · %d 次播放 · %.1f 小时",
		board.Period.SummaryPrefix, board.TotalUsers, board.TotalPlays, hours)
	switch {
	case len(board.Movies) > 0 && len(board.Shows) > 0:
		summary += fmt.Sprintf("  |  双冠：《%s》×《%s》", board.Movies[0].Title, board.Shows[0].Title)
	case len(board.Movies) > 0:
		summary += fmt.Sprintf("  |  冠军：《%s》", board.Movies[0].Title)
	case len(board.Shows) > 0:
		summary += fmt.Sprintf("  |  冠军：《%s》", board.Shows[0].Title)
	}

	toEntries := func(items []rankItemStat) []posterEntry {
		out := make([]posterEntry, 0, min(len(items), 5))
		for i := 0; i < len(items) && i < 5; i++ {
			out = append(out, posterEntry{
				Rank:   i + 1,
				Title:  items[i].Title,
				Users:  items[i].Users,
				Plays:  items[i].Plays,
				Hours:  float64(items[i].DurationSec) / 3600.0,
				Unit:   items[i].Unit,
				Poster: items[i].Poster,
			})
		}
		return out
	}

	return renderStyle10Poster(posterInput{
		Masthead:    fullMasthead,
		Headline:    board.Period.Headline,
		SummaryLine: summary,
		Movies:      toEntries(board.Movies),
		Shows:       toEntries(board.Shows),
	}, pal, getPosterFonts(a.dataDir))
}

func maskUserName(name string) string {
	rs := []rune(strings.TrimSpace(name))
	switch len(rs) {
	case 0:
		return "***"
	case 1:
		return string(rs[0]) + "*"
	case 2:
		return string(rs[0]) + "*"
	default:
		return string(rs[0]) + strings.Repeat("*", min(3, len(rs)-2)) + string(rs[len(rs)-1])
	}
}

// buildRankCaptions 生成图文下方的排行榜文案：
// - htmlCaption：用于模式 A 独立 Telegram Bot（带 <b> 粗体分段，且严格转义片名/用户名）
// - plainTitle / plainBody：用于模式 B host.notify（纯文本多行，宿主自动安全转义）
func buildRankCaptions(board *rankBoard, cfg RankNotifySettings) (htmlCaption, plainTitle, plainBody string) {
	hours := float64(board.TotalDurSec) / 3600.0
	plainTitle = "🏆 " + board.Period.TitlePrefix
	summaryLine := fmt.Sprintf("📊 全服总计：%d 位观众 · %d 次播放 · %.1f 小时",
		board.TotalUsers, board.TotalPlays, hours)

	var hb, pb strings.Builder
	fmt.Fprintf(&hb, "<b>%s</b>\n%s", html.EscapeString(plainTitle), html.EscapeString(summaryLine))
	pb.WriteString(summaryLine)

	if len(board.Movies) > 0 {
		hdr := fmt.Sprintf("🎬 热门电影 Top %d", len(board.Movies))
		fmt.Fprintf(&hb, "\n\n<b>%s</b>", hdr)
		fmt.Fprintf(&pb, "\n\n%s", hdr)
		for i, m := range board.Movies {
			line := fmt.Sprintf("%d. %s — %d人观看 · %d次 · %.1f小时",
				i+1, m.Title, m.Users, m.Plays, float64(m.DurationSec)/3600.0)
			fmt.Fprintf(&hb, "\n%s", html.EscapeString(line))
			fmt.Fprintf(&pb, "\n%s", line)
		}
	}

	if len(board.Shows) > 0 {
		hdr := fmt.Sprintf("📺 热门剧集 Top %d", len(board.Shows))
		fmt.Fprintf(&hb, "\n\n<b>%s</b>", hdr)
		fmt.Fprintf(&pb, "\n\n%s", hdr)
		for i, sh := range board.Shows {
			line := fmt.Sprintf("%d. %s — %d人观看 · %d集 · %.1f小时",
				i+1, sh.Title, sh.Users, sh.Plays, float64(sh.DurationSec)/3600.0)
			fmt.Fprintf(&hb, "\n%s", html.EscapeString(line))
			fmt.Fprintf(&pb, "\n%s", line)
		}
	}

	if cfg.IncludeTopUsers && len(board.TopUsers) > 0 {
		hdr := fmt.Sprintf("👑 观影达人 Top %d", len(board.TopUsers))
		fmt.Fprintf(&hb, "\n\n<b>%s</b>", hdr)
		fmt.Fprintf(&pb, "\n\n%s", hdr)
		for i, u := range board.TopUsers {
			uname := u.UserName
			if cfg.MaskUserNames {
				uname = maskUserName(uname)
			}
			line := fmt.Sprintf("%d. %s — %d次 · %.1f小时", i+1, uname, u.Plays, float64(u.DurationSec)/3600.0)
			fmt.Fprintf(&hb, "\n%s", html.EscapeString(line))
			fmt.Fprintf(&pb, "\n%s", line)
		}
	}

	return hb.String(), plainTitle, pb.String()
}

func parseChatIDs(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) >= rankMaxChats {
			break
		}
	}
	return out
}

func maskBotToken(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	if len(tok) <= 10 {
		return "****"
	}
	return tok[:6] + "******" + tok[len(tok)-4:]
}

func (a *app) tgHTTPClient() *http.Client {
	if a.httpClient != nil {
		return a.httpClient
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment
	return &http.Client{
		Transport: tr,
		Timeout:   45 * time.Second,
	}
}

type tgAPIResp struct {
	OK          bool            `json:"ok"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// sendRankTelegramDirect 模式 A：由插件直连 Telegram Bot API 推送到指定群组/频道/Topic。
func (a *app) sendRankTelegramDirect(ctx context.Context, cfg RankNotifySettings, photoJPEG []byte, htmlCaption, plainTitle string, board *rankBoard) (int, error) {
	cfg.normalize()
	if cfg.TGBotToken == "" {
		return 0, errors.New("请先填写独立推送的 Telegram Bot Token")
	}
	chats := parseChatIDs(cfg.TGChatIDs)
	if len(chats) == 0 {
		return 0, errors.New("请先填写至少一个目标 Chat ID（群组一般为 -100 开头的数字）")
	}
	u, err := url.Parse(cfg.TGAPIURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return 0, errors.New("Telegram API 地址无效，应为 http:// 或 https:// 开头")
	}

	needSplit := utf8.RuneCountInString(htmlCaption) > rankTGCaptionLimit
	photoCaption := htmlCaption
	if needSplit {
		hours := float64(board.TotalDurSec) / 3600.0
		photoCaption = fmt.Sprintf("<b>%s</b>\n%s",
			html.EscapeString(plainTitle),
			html.EscapeString(fmt.Sprintf("📊 全服总计：%d 位观众 · %d 次播放 · %.1f 小时（完整榜单见下条）",
				board.TotalUsers, board.TotalPlays, hours)))
	}

	client := a.tgHTTPClient()
	baseURL := cfg.TGAPIURL + "/bot" + cfg.TGBotToken
	reusedFileID := ""
	sent := 0
	var lastErr error

	for idx, chatID := range chats {
		if idx > 0 {
			select {
			case <-ctx.Done():
				return sent, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
		fid, err := tgSendPhotoWithRetry(ctx, client, baseURL, chatID, cfg.TGTopicID, cfg.TGSilent, photoJPEG, reusedFileID, photoCaption)
		if err != nil {
			lastErr = fmt.Errorf("Chat %s 发送海报失败: %w", chatID, err)
			continue
		}
		if fid != "" && reusedFileID == "" {
			reusedFileID = fid
		}
		if needSplit {
			for _, chunk := range splitHTMLByLines(htmlCaption, rankTGTextLimit-64) {
				if err := tgSendMessageWithRetry(ctx, client, baseURL, chatID, cfg.TGTopicID, cfg.TGSilent, chunk); err != nil {
					lastErr = fmt.Errorf("Chat %s 发送榜单文字失败: %w", chatID, err)
					break
				}
			}
		}
		sent++
	}
	if sent == 0 && lastErr != nil {
		return 0, lastErr
	}
	return sent, lastErr
}

func tgSendPhotoWithRetry(ctx context.Context, client *http.Client, baseURL, chatID string, topicID int, silent bool, photoJPEG []byte, fileID, caption string) (string, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		var (
			req *http.Request
			err error
		)
		if fileID != "" {
			payload := map[string]any{
				"chat_id":              chatID,
				"photo":                fileID,
				"caption":              caption,
				"parse_mode":           "HTML",
				"disable_notification": silent,
			}
			if topicID > 0 {
				payload["message_thread_id"] = topicID
			}
			b, _ := json.Marshal(payload)
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/sendPhoto", bytes.NewReader(b))
			if err == nil {
				req.Header.Set("Content-Type", "application/json")
			}
		} else {
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			_ = mw.WriteField("chat_id", chatID)
			_ = mw.WriteField("caption", caption)
			_ = mw.WriteField("parse_mode", "HTML")
			_ = mw.WriteField("disable_notification", strconv.FormatBool(silent))
			if topicID > 0 {
				_ = mw.WriteField("message_thread_id", strconv.Itoa(topicID))
			}
			part, perr := mw.CreateFormFile("photo", "leaderboard.jpg")
			if perr != nil {
				return "", perr
			}
			if _, perr := part.Write(photoJPEG); perr != nil {
				return "", perr
			}
			if perr := mw.Close(); perr != nil {
				return "", perr
			}
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/sendPhoto", &buf)
			if err == nil {
				req.Header.Set("Content-Type", mw.FormDataContentType())
			}
		}
		if err != nil {
			return "", err
		}

		resBody, retryAfter, permanent, err := doTGRequest(client, req)
		if err == nil {
			var msg struct {
				Photo []struct {
					FileID string `json:"file_id"`
				} `json:"photo"`
			}
			if json.Unmarshal(resBody, &msg) == nil && len(msg.Photo) > 0 {
				return msg.Photo[len(msg.Photo)-1].FileID, nil
			}
			return fileID, nil
		}
		lastErr = err
		if permanent || attempt == 3 {
			break
		}
		wait := time.Duration(attempt*2) * time.Second
		if retryAfter > 0 {
			if retryAfter > 60 {
				break
			}
			wait = time.Duration(retryAfter) * time.Second
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
	return "", lastErr
}

func tgSendMessageWithRetry(ctx context.Context, client *http.Client, baseURL, chatID string, topicID int, silent bool, text string) error {
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
		"disable_notification":     silent,
	}
	if topicID > 0 {
		payload["message_thread_id"] = topicID
	}
	b, _ := json.Marshal(payload)

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/sendMessage", bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		_, retryAfter, permanent, err := doTGRequest(client, req)
		if err == nil {
			return nil
		}
		lastErr = err
		if permanent || attempt == 3 {
			break
		}
		wait := time.Duration(attempt*2) * time.Second
		if retryAfter > 0 {
			if retryAfter > 60 {
				break
			}
			wait = time.Duration(retryAfter) * time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return lastErr
}

func doTGRequest(client *http.Client, req *http.Request) (result json.RawMessage, retryAfter int, permanent bool, err error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, false, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var r tgAPIResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, 0, resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429, fmt.Errorf("Telegram 返回异常 HTTP %d", resp.StatusCode)
	}
	if r.OK {
		return r.Result, 0, false, nil
	}
	code := r.ErrorCode
	if code == 0 {
		code = resp.StatusCode
	}
	if r.Parameters != nil && r.Parameters.RetryAfter > 0 {
		retryAfter = r.Parameters.RetryAfter
	}
	perm := code >= 400 && code < 500 && code != 429
	msg := r.Description
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", code)
	}
	return nil, retryAfter, perm, fmt.Errorf("Telegram API 错误 (%d): %s", code, msg)
}

func splitHTMLByLines(s string, maxRunes int) []string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return []string{s}
	}
	lines := strings.Split(s, "\n")
	var out []string
	var cur strings.Builder
	curLen := 0
	for _, l := range lines {
		ln := utf8.RuneCountInString(l) + 1
		if curLen > 0 && curLen+ln > maxRunes {
			out = append(out, cur.String())
			cur.Reset()
			curLen = 0
		}
		if curLen > 0 {
			cur.WriteByte('\n')
		}
		cur.WriteString(l)
		curLen += ln
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// deliverRankNotify 执行一次完整的排行榜生成与推送（同时供计划任务与测试按钮调用）。
func (a *app) deliverRankNotify(ctx context.Context, h *sdk.Host, cfg RankNotifySettings, paletteIdx int, persistPalette bool, allowDemo bool) (msg string, skipped bool, err error) {
	cfg.normalize()
	now := a.repo.now()
	board, err := a.buildLeaderboard(ctx, h, cfg, now)
	if err != nil {
		return "", false, err
	}
	if board.TotalPlays == 0 {
		if allowDemo {
			board = buildDemoLeaderboard(cfg, now)
		} else if cfg.SkipWhenEmpty {
			return "统计周期内无播放记录，跳过排行榜推送", true, nil
		}
	} else {
		a.fetchBoardPosters(ctx, h, board)
	}

	_, pal := a.pickRankPalette(ctx, paletteIdx, persistPalette)
	jpegBytes, err := a.renderBoardPoster(board, cfg, pal)
	if err != nil {
		return "", false, err
	}
	htmlCaption, plainTitle, plainBody := buildRankCaptions(board, cfg)

	if cfg.Mode == "host" {
		if h == nil {
			return "", false, errors.New("宿主未就绪")
		}
		res, err := h.Notify(ctx, sdk.NotifyRequest{
			Title:         plainTitle,
			Body:          plainBody,
			Severity:      "info",
			Tag:           "rank_leaderboard",
			PhotoBase64:   base64.StdEncoding.EncodeToString(jpegBytes),
			PhotoFilename: "leaderboard.jpg",
		})
		if err != nil {
			return "", false, err
		}
		if !res.HasSubscriber {
			return "未开启「插件通知（plugin.notification）」接收渠道，请先在 NovaEmby 通知页面启用", true, nil
		}
		demoSuffix := ""
		if board.IsDemo {
			demoSuffix = "（当前周期无真实播放，已使用示例数据）"
		}
		return fmt.Sprintf("已通过 NovaEmby 通知渠道推送%s（配色：%s，电影 %d 部 / 剧集 %d 部）%s",
			board.Period.TitlePrefix, pal.Name, len(board.Movies), len(board.Shows), demoSuffix), false, nil
	}

	sent, sendErr := a.sendRankTelegramDirect(ctx, cfg, jpegBytes, htmlCaption, plainTitle, board)
	if sendErr != nil && sent == 0 {
		return "", false, sendErr
	}
	demoSuffix := ""
	if board.IsDemo {
		demoSuffix = "（当前周期无真实播放，已使用示例数据）"
	}
	out := fmt.Sprintf("已直推 Telegram %d 个群组/会话（%s，配色：%s，电影 %d 部 / 剧集 %d 部）%s",
		sent, board.Period.TitlePrefix, pal.Name, len(board.Movies), len(board.Shows), demoSuffix)
	if sendErr != nil {
		out += "；部分失败：" + sendErr.Error()
	}
	return out, false, nil
}

// 6. 计划任务 RankNotify：定时生成电影杂志风格海报并推送播放排行榜
func (a *app) taskRankNotify(h *sdk.Host, t *sdk.Task) (string, error) {
	ui := a.repo.LoadUISettings(t.Context)
	cfg := ui.RankNotify
	cfg.normalize()
	if cfg.Mode == "telegram" && (cfg.TGBotToken == "" || len(parseChatIDs(cfg.TGChatIDs)) == 0) {
		return "", sdk.Skip("尚未配置独立 Telegram Bot Token 或目标 Chat ID，跳过排行榜推送")
	}
	t.Progress(20)
	msg, skipped, err := a.deliverRankNotify(t.Context, h, cfg, -1, true, false)
	if err != nil {
		return "", err
	}
	if skipped {
		return "", sdk.Skip(msg)
	}
	t.Progress(100)
	return msg, nil
}
