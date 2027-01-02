package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// PlaybackActivityRow 对应 Emby Playback Reporting 的 PlaybackActivity 表 12 列。
type PlaybackActivityRow struct {
	RowID            int64
	DateCreated      string // YYYY-MM-DD HH:MM:SS.fffffff（宿主本地时区，与 Emby 一致）
	UserId           string
	ItemId           string
	ItemType         string
	ItemName         string
	PlaybackMethod   string
	ClientName       string
	DeviceName       string
	PlayDuration     int
	PauseDuration    int
	RemoteAddress    string
	TranscodeReasons string
}

// SavedQuery 自定义查询模板。
type SavedQuery struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Query string `json:"query"`
}

// DynamicLibRule 热门动态媒体库同步规则（替代原版 Emby ActivityPlaylists）。
type DynamicLibRule struct {
	ExternalID string `json:"externalId"`
	Name       string `json:"name"`
	Type       string `json:"type"` // movies / tvshows / mixed
	Days       int    `json:"days"` // 1..3650
	Size       int    `json:"size"` // 1..500
	Enabled    bool   `json:"enabled"`
}

// RankNotifySettings 播放排行榜图文推送设置（1.1.0 新增）。
type RankNotifySettings struct {
	Mode             string `json:"mode"`                       // "telegram"（独立群组直推）或 "host"（复用 NovaEmby 系统通知）
	Period           string `json:"period"`                     // yesterday / last_24h / last_week / last_7d / last_month / last_30d
	TopN             int    `json:"topN"`                       // 文案展示名次上限（1..15，默认 5；海报固定展示最多前 5）
	Masthead         string `json:"masthead"`                   // 可选自定义顶部刊头（留空自动用 "{ServerName} MAGAZINE"）
	IncludeTopUsers  bool   `json:"includeTopUsers"`            // 文案底部附带观影达人 Top 3（默认 false）
	MaskUserNames    bool   `json:"maskUserNames"`              // 附带观影达人时用户名打码（默认 true）
	SkipWhenEmpty    bool   `json:"skipWhenEmpty"`              // 周期内 0 播放时跳过推送（默认 true）
	TGAPIURL         string `json:"tgApiUrl"`                   // 可选 TG API 反代地址（留空用 https://api.telegram.org）
	TGBotToken       string `json:"tgBotToken,omitempty"`       // 模式 A 独立 Bot Token（GET 接口不回传明文，仅内部存储）
	TGBotTokenSet    bool   `json:"tgBotTokenSet,omitempty"`    // 仅供 GET 接口提示前端是否已配置 Token
	TGBotTokenMasked string `json:"tgBotTokenMasked,omitempty"` // 仅供 GET 接口脱敏展示
	ClearTGBotToken  bool   `json:"clearTgBotToken,omitempty"`  // 仅供 PUT 接口清空已存 Token
	TGChatIDs        string `json:"tgChatIds"`                  // 逗号或换行分隔的群组/频道 Chat ID
	TGTopicID        int    `json:"tgTopicId"`                  // 可选超级群 Topic 话题 ID（message_thread_id）
	TGSilent         bool   `json:"tgSilent"`                   // 静音发送
}

func defaultRankNotifySettings() RankNotifySettings {
	return RankNotifySettings{
		Mode:            "telegram",
		Period:          "yesterday",
		TopN:            5,
		IncludeTopUsers: false,
		MaskUserNames:   true,
		SkipWhenEmpty:   true,
		TGAPIURL:        "https://api.telegram.org",
	}
}

func (c *RankNotifySettings) normalize() {
	switch strings.ToLower(strings.TrimSpace(c.Mode)) {
	case "host":
		c.Mode = "host"
	default:
		c.Mode = "telegram"
	}
	switch strings.ToLower(strings.TrimSpace(c.Period)) {
	case "yesterday", "last_24h", "last_week", "last_7d", "last_month", "last_30d":
		c.Period = strings.ToLower(strings.TrimSpace(c.Period))
	default:
		c.Period = "yesterday"
	}
	if c.TopN < 1 {
		c.TopN = 5
	}
	if c.TopN > 15 {
		c.TopN = 15
	}
	c.Masthead = strings.TrimSpace(c.Masthead)
	if len([]rune(c.Masthead)) > 48 {
		c.Masthead = string([]rune(c.Masthead)[:48])
	}
	c.TGAPIURL = strings.TrimRight(strings.TrimSpace(c.TGAPIURL), "/")
	if c.TGAPIURL == "" {
		c.TGAPIURL = "https://api.telegram.org"
	}
	c.TGBotToken = strings.TrimSpace(c.TGBotToken)
	c.TGChatIDs = strings.TrimSpace(c.TGChatIDs)
	if c.TGTopicID < 0 {
		c.TGTopicID = 0
	}
	c.TGBotTokenSet = false
	c.TGBotTokenMasked = ""
	c.ClearTGBotToken = false
}

// PluginUISettings 插件自维护的 UI 与业务设置（保存在 SQLite PluginKV 表中）。
type PluginUISettings struct {
	ColourPalette         []string           `json:"colourPalette"`
	DynamicLibRules       []DynamicLibRule   `json:"dynamicLibRules"`
	MaxDataAgeMonths      int                `json:"maxDataAgeMonths"`
	IgnoreShorterThanSec  int                `json:"ignoreShorterThanSec"`
	MaxBackupFiles        int                `json:"maxBackupFiles"`
	BackupOnRetentionTrim bool               `json:"backupOnRetentionTrim"`
	RankNotify            RankNotifySettings `json:"rankNotify"`
}

// NewMediaRecord 暂存自上次新片汇报以来收到的 metadata.item_ready 条目。
type NewMediaRecord struct {
	ID          int64
	ItemID      string
	ItemType    string
	Name        string
	SeriesName  string
	SeasonNum   int
	EpisodeNum  int
	Year        int
	LibraryID   string
	LibraryName string
	AddedAt     int64
}

var defaultColourPalette = []string{
	"#6366F1", "#10B981", "#F59E0B", "#EC4899", "#06B6D4",
	"#8B5CF6", "#EF4444", "#14B8A6", "#F97316", "#3B82F6",
	"#84CC16", "#D946EF", "#0EA5E9", "#EAB308", "#F43F5E",
}

var defaultSavedQueries = []SavedQuery{
	{
		ID:    "builtin-recent-50",
		Name:  "最近 50 条播放记录",
		Query: "SELECT rowid, DateCreated, UserId, ItemType, ItemName, PlaybackMethod, ClientName, DeviceName, (PlayDuration - PauseDuration) AS NetSeconds, RemoteAddress\nFROM PlaybackActivity\nORDER BY DateCreated DESC\nLIMIT 50",
	},
	{
		ID:    "builtin-top-movies",
		Name:  "近 30 天热门电影 Top 20",
		Query: "SELECT ItemName AS Movie, COUNT(1) AS Plays, SUM(PlayDuration - PauseDuration) AS TotalSeconds\nFROM PlaybackActivity\nWHERE ItemType = 'Movie' AND DateCreated >= datetime('now', '-30 days', 'localtime')\nGROUP BY ItemName\nORDER BY Plays DESC, TotalSeconds DESC\nLIMIT 20",
	},
	{
		ID:    "builtin-user-summary",
		Name:  "各用户累计观看时长与次数",
		Query: "SELECT UserId, COUNT(1) AS Plays, SUM(PlayDuration - PauseDuration) AS TotalSeconds\nFROM PlaybackActivity\nWHERE UserId NOT IN (SELECT UserId FROM UserList)\nGROUP BY UserId\nORDER BY TotalSeconds DESC",
	},
	{
		ID:    "builtin-client-device",
		Name:  "客户端与设备使用分布",
		Query: "SELECT ClientName, DeviceName, COUNT(1) AS Plays, SUM(PlayDuration - PauseDuration) AS TotalSeconds\nFROM PlaybackActivity\nGROUP BY ClientName, DeviceName\nORDER BY Plays DESC",
	},
}

const dateTimeLayout = "2006-01-02 15:04:05.0000000"

type Repo struct {
	mu      sync.RWMutex
	db      *sql.DB
	roDB    *sql.DB
	dbPath  string
	zone    *time.Location
	nowFunc func() time.Time
}

func OpenRepo(dbPath string, zone *time.Location) (*Repo, error) {
	if zone == nil {
		zone = time.Local
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("创建数据库目录失败: %w", err)
	}
	rwDSN := sqliteDSN(dbPath, false)
	db, err := sql.Open("sqlite", rwDSN)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	db.SetMaxOpenConns(1) // 串行化写入，杜绝 SQLITE_BUSY
	db.SetMaxIdleConns(1)

	r := &Repo{db: db, dbPath: dbPath, zone: zone, nowFunc: time.Now}
	if err := r.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}

	roDSN := sqliteDSN(dbPath, true)
	roDB, err := sql.Open("sqlite", roDSN)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("打开只读 SQLite 失败: %w", err)
	}
	roDB.SetMaxOpenConns(4)
	roDB.SetMaxIdleConns(2)
	r.roDB = roDB
	return r, nil
}

func sqliteDSN(dbPath string, readOnly bool) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath)}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(ON)")
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "temp_store(MEMORY)")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (r *Repo) Close() error {
	var err1, err2 error
	if r.roDB != nil {
		err1 = r.roDB.Close()
	}
	if r.db != nil {
		err2 = r.db.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

func (r *Repo) now() time.Time {
	return r.nowFunc().In(r.zone)
}

func (r *Repo) formatDateTime(t time.Time) string {
	return t.In(r.zone).Format(dateTimeLayout)
}

// parseStoredDateTime 兼容 Emby 各种历史日期格式（本地时间、UTC Z、带时区偏移）。
func (r *Repo) parseStoredDateTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	utcLayouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.9999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02T15:04:05.9999999Z07:00",
	}
	for _, layout := range utcLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.In(r.zone), true
		}
	}
	localLayouts := []string{
		"2006-01-02 15:04:05.9999999",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04:05.9999999",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range localLayouts {
		if t, err := time.ParseInLocation(layout, s, r.zone); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (r *Repo) initSchema() error {
	stmts := []string{
		// 严格保留 Emby Playback Reporting 的表名与 12 列定义，第三方自定义 SQL 100% 直接可用
		`CREATE TABLE IF NOT EXISTS PlaybackActivity (
			DateCreated DATETIME NOT NULL,
			UserId TEXT,
			ItemId TEXT,
			ItemType TEXT,
			ItemName TEXT,
			PlaybackMethod TEXT,
			ClientName TEXT,
			DeviceName TEXT,
			PlayDuration INT,
			PauseDuration INT,
			RemoteAddress TEXT,
			TranscodeReasons TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS UserList (UserId TEXT PRIMARY KEY)`,
		`CREATE INDEX IF NOT EXISTS idx_pa_date ON PlaybackActivity(DateCreated)`,
		`CREATE INDEX IF NOT EXISTS idx_pa_user_date ON PlaybackActivity(UserId, DateCreated)`,
		`CREATE INDEX IF NOT EXISTS idx_pa_type_date ON PlaybackActivity(ItemType, DateCreated)`,
		`CREATE INDEX IF NOT EXISTS idx_pa_item ON PlaybackActivity(ItemId)`,
		`CREATE INDEX IF NOT EXISTS idx_pa_dedupe ON PlaybackActivity(DateCreated, UserId, ItemId)`,

		// 插件自维护元数据表（不污染 PlaybackActivity 与 UserList）
		`CREATE TABLE IF NOT EXISTS PluginKV (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS ItemSeriesMap (
			ItemId TEXT PRIMARY KEY,
			SeriesId TEXT NOT NULL,
			SeriesName TEXT NOT NULL DEFAULT '',
			UpdatedAt INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS NewMediaBuffer (
			Id INTEGER PRIMARY KEY AUTOINCREMENT,
			ItemId TEXT NOT NULL,
			ItemType TEXT NOT NULL,
			Name TEXT NOT NULL,
			SeriesName TEXT NOT NULL DEFAULT '',
			SeasonNum INTEGER NOT NULL DEFAULT 0,
			EpisodeNum INTEGER NOT NULL DEFAULT 0,
			Year INTEGER NOT NULL DEFAULT 0,
			LibraryId TEXT NOT NULL DEFAULT '',
			LibraryName TEXT NOT NULL DEFAULT '',
			AddedAt INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_nmb_added ON NewMediaBuffer(AddedAt)`,
	}
	for _, stmt := range stmts {
		if _, err := r.db.Exec(stmt); err != nil {
			return fmt.Errorf("初始化表结构失败: %w", err)
		}
	}
	// 兼容从外部迁入的老版本 Emby playback_reporting.db（可能缺少后几列）
	existing := map[string]bool{}
	rows, err := r.db.Query(`PRAGMA table_info('PlaybackActivity')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil {
			existing[strings.ToLower(name)] = true
		}
	}
	rows.Close()
	required := [][2]string{
		{"DateCreated", "DATETIME"},
		{"UserId", "TEXT"},
		{"ItemId", "TEXT"},
		{"ItemType", "TEXT"},
		{"ItemName", "TEXT"},
		{"PlaybackMethod", "TEXT"},
		{"ClientName", "TEXT"},
		{"DeviceName", "TEXT"},
		{"PlayDuration", "INT"},
		{"PauseDuration", "INT"},
		{"RemoteAddress", "TEXT"},
		{"TranscodeReasons", "TEXT"},
	}
	for _, col := range required {
		if !existing[strings.ToLower(col[0])] {
			if _, err := r.db.Exec(`ALTER TABLE PlaybackActivity ADD COLUMN ` + col[0] + ` ` + col[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// ───── PluginKV 持久化读写 ─────

func (r *Repo) GetKV(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM PluginKV WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return val, err == nil, err
}

func (r *Repo) SetKV(ctx context.Context, key, val string) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO PluginKV (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, val)
	return err
}

func (r *Repo) LoadUISettings(ctx context.Context) PluginUISettings {
	s := PluginUISettings{
		ColourPalette:         append([]string(nil), defaultColourPalette...),
		DynamicLibRules:       []DynamicLibRule{},
		MaxDataAgeMonths:      0,
		IgnoreShorterThanSec:  0,
		MaxBackupFiles:        10,
		BackupOnRetentionTrim: true,
		RankNotify:            defaultRankNotifySettings(),
	}
	if raw, ok, err := r.GetKV(ctx, "ui_settings"); err == nil && ok {
		var saved PluginUISettings
		// 保留未包含 rankNotify 字段的 1.0.0 老数据默认值
		saved.RankNotify = defaultRankNotifySettings()
		if json.Unmarshal([]byte(raw), &saved) == nil {
			if len(saved.ColourPalette) > 0 {
				s.ColourPalette = saved.ColourPalette
			}
			if saved.DynamicLibRules != nil {
				s.DynamicLibRules = saved.DynamicLibRules
			}
			s.MaxDataAgeMonths = saved.MaxDataAgeMonths
			s.IgnoreShorterThanSec = saved.IgnoreShorterThanSec
			if saved.MaxBackupFiles > 0 {
				s.MaxBackupFiles = saved.MaxBackupFiles
			}
			s.BackupOnRetentionTrim = saved.BackupOnRetentionTrim
			saved.RankNotify.normalize()
			s.RankNotify = saved.RankNotify
		}
	}
	return s
}

func (r *Repo) SaveUISettings(ctx context.Context, s PluginUISettings) error {
	if len(s.ColourPalette) == 0 {
		s.ColourPalette = append([]string(nil), defaultColourPalette...)
	}
	if s.DynamicLibRules == nil {
		s.DynamicLibRules = []DynamicLibRule{}
	}
	if s.MaxBackupFiles < 1 {
		s.MaxBackupFiles = 1
	}
	if s.MaxBackupFiles > 100 {
		s.MaxBackupFiles = 100
	}
	s.RankNotify.normalize()
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return r.SetKV(ctx, "ui_settings", string(b))
}

func (r *Repo) LoadSavedQueries(ctx context.Context) []SavedQuery {
	if raw, ok, err := r.GetKV(ctx, "saved_queries"); err == nil && ok {
		var list []SavedQuery
		if json.Unmarshal([]byte(raw), &list) == nil {
			return list
		}
	}
	out := make([]SavedQuery, len(defaultSavedQueries))
	copy(out, defaultSavedQueries)
	return out
}

func (r *Repo) SaveQueries(ctx context.Context, list []SavedQuery) error {
	if list == nil {
		list = []SavedQuery{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return r.SetKV(ctx, "saved_queries", string(b))
}

func (r *Repo) UpsertItemSeries(ctx context.Context, itemID, seriesID, seriesName string) {
	if itemID == "" || seriesID == "" {
		return
	}
	_, _ = r.db.ExecContext(ctx,
		`INSERT INTO ItemSeriesMap (ItemId, SeriesId, SeriesName, UpdatedAt) VALUES (?, ?, ?, ?)
		 ON CONFLICT(ItemId) DO UPDATE SET SeriesId = excluded.SeriesId, SeriesName = excluded.SeriesName, UpdatedAt = excluded.UpdatedAt`,
		itemID, seriesID, seriesName, time.Now().Unix())
}

// ───── 播放记录 CRUD ─────

func (r *Repo) InsertActivity(ctx context.Context, row PlaybackActivityRow) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO PlaybackActivity (
			DateCreated, UserId, ItemId, ItemType, ItemName,
			PlaybackMethod, ClientName, DeviceName,
			PlayDuration, PauseDuration, RemoteAddress, TranscodeReasons
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.DateCreated, row.UserId, row.ItemId, row.ItemType, row.ItemName,
		row.PlaybackMethod, row.ClientName, row.DeviceName,
		row.PlayDuration, row.PauseDuration, row.RemoteAddress, row.TranscodeReasons)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *Repo) UpdateActivityDuration(ctx context.Context, rowID int64, playDur, pauseDur int, itemName, method string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE PlaybackActivity
		    SET PlayDuration = ?, PauseDuration = ?,
		        ItemName = CASE WHEN ? <> '' THEN ? ELSE ItemName END,
		        PlaybackMethod = CASE WHEN ? <> '' THEN ? ELSE PlaybackMethod END
		  WHERE rowid = ?`,
		playDur, pauseDur, itemName, itemName, method, method, rowID)
	return err
}

func (r *Repo) DeleteActivityRow(ctx context.Context, rowID int64) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM PlaybackActivity WHERE rowid = ?`, rowID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *Repo) CountActivities(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM PlaybackActivity`).Scan(&n)
	return n, err
}

func (r *Repo) DeleteOldData(ctx context.Context, before time.Time) (int64, error) {
	cutoff := r.formatDateTime(before)
	res, err := r.db.ExecContext(ctx, `DELETE FROM PlaybackActivity WHERE DateCreated < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ───── UserList（忽略用户列表）─────

func (r *Repo) GetIgnoredUsers(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT UserId FROM UserList`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err == nil && uid != "" {
			out = append(out, uid)
		}
	}
	return out, rows.Err()
}

func (r *Repo) ManageIgnoredUser(ctx context.Context, action, userID string) error {
	uid := normalizeUUIDKey(userID)
	if uid == "" {
		return errors.New("userId 不能为空")
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "add":
		_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO UserList (UserId) VALUES (?)`, uid)
		return err
	case "remove":
		_, err := r.db.ExecContext(ctx, `DELETE FROM UserList WHERE lower(replace(UserId, '-', '')) = ?`, uid)
		return err
	default:
		return fmt.Errorf("不支持的操作: %s", action)
	}
}

func (r *Repo) RemoveUnknownUsers(ctx context.Context, knownIDs []string) (int64, error) {
	if len(knownIDs) == 0 {
		return 0, errors.New("有效用户列表为空，拒绝清理以防误删")
	}
	norm := make([]string, 0, len(knownIDs))
	seen := map[string]bool{}
	for _, id := range knownIDs {
		k := normalizeUUIDKey(id)
		if k != "" && !seen[k] {
			seen[k] = true
			norm = append(norm, k)
		}
	}
	if len(norm) == 0 {
		return 0, errors.New("有效用户列表为空，拒绝清理以防误删")
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(norm)), ",")
	args := make([]any, len(norm))
	for i, v := range norm {
		args[i] = v
	}
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM PlaybackActivity WHERE UserId IS NULL OR UserId = '' OR lower(replace(UserId, '-', '')) NOT IN (`+ph+`)`,
		args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ───── 报表查询（全部参数化 SQL，杜绝注入）─────

func (r *Repo) GetTypeFilterList(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT ItemType FROM PlaybackActivity WHERE ItemType IS NOT NULL AND ItemType <> '' ORDER BY ItemType`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err == nil {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func dateRangeBounds(days int, endDate time.Time) (string, string, time.Time, time.Time) {
	if days <= 0 {
		days = 7
	}
	if days > 3650 {
		days = 3650
	}
	endDay := time.Date(endDate.Year(), endDate.Month(), endDate.Day(), 23, 59, 59, 999000000, endDate.Location())
	startDay := endDay.AddDate(0, 0, -(days - 1))
	startStr := startDay.Format("2006-01-02") + " 00:00:00"
	endStr := endDay.Format("2006-01-02") + " 23:59:59.9999999"
	return startStr, endStr, startDay, endDay
}

func appendTypeFilter(conds *[]string, args *[]any, types []string) {
	clean := make([]string, 0, len(types))
	for _, t := range types {
		t = strings.TrimSpace(t)
		if t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(clean)), ",")
	*conds = append(*conds, `ItemType IN (`+ph+`)`)
	for _, t := range clean {
		*args = append(*args, t)
	}
}

func appendUserMatchFilter(conds *[]string, args *[]any, userIDs []string) {
	if len(userIDs) == 0 {
		return
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(userIDs)), ",")
	*conds = append(*conds, `lower(replace(UserId, '-', '')) IN (`+ph+`)`)
	for _, id := range userIDs {
		*args = append(*args, normalizeUUIDKey(id))
	}
}

const excludeIgnoredCond = `lower(replace(COALESCE(UserId, ''), '-', '')) NOT IN (SELECT lower(replace(UserId, '-', '')) FROM UserList)`

// GetUsageForDays 按用户+日期汇总播放次数或净时长（PlayActivity）。
func (r *Repo) GetUsageForDays(ctx context.Context, days int, endDate time.Time, types []string, dataType string, ignoreShorter int) (map[string]map[string]int, error) {
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	agg := `SUM(MAX(PlayDuration - PauseDuration, 0))`
	if strings.EqualFold(dataType, "count") {
		agg = `COUNT(1)`
	}
	conds := []string{`DateCreated >= ?`, `DateCreated <= ?`, excludeIgnoredCond}
	args := []any{startStr, endStr}
	appendTypeFilter(&conds, &args, types)
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT COALESCE(NULLIF(UserId, ''), 'unknown'), substr(DateCreated, 1, 10) AS d, ` + agg + `
	        FROM PlaybackActivity
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY COALESCE(NULLIF(UserId, ''), 'unknown'), d
	       ORDER BY 1, 2 ASC`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]int{}
	for rows.Next() {
		var uid, day string
		var val int
		if err := rows.Scan(&uid, &day, &val); err != nil {
			return nil, err
		}
		if out[uid] == nil {
			out[uid] = map[string]int{}
		}
		out[uid][day] += val
	}
	return out, rows.Err()
}

// GetUsageForUserDate 返回某用户某天的播放明细（/{UserID}/{Date}/GetItems）。
func (r *Repo) GetUsageForUserDate(ctx context.Context, date string, userIDs []string, types []string, ignoreShorter int) ([]map[string]any, error) {
	conds := []string{`DateCreated >= ?`, `DateCreated <= ?`}
	args := []any{date + " 00:00:00", date + " 23:59:59.9999999"}
	appendUserMatchFilter(&conds, &args, userIDs)
	appendTypeFilter(&conds, &args, types)
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT CAST(DateCreated AS TEXT), ItemId, ItemType, ItemName, ClientName, PlaybackMethod, DeviceName,
	             MAX(PlayDuration - PauseDuration, 0), rowid, COALESCE(RemoteAddress, '')
	        FROM PlaybackActivity
	       WHERE ` + strings.Join(conds, " AND ") + `
	       ORDER BY DateCreated ASC`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var dt, itemID, itemType, itemName, client, method, device, remote string
		var dur int
		var rowID int64
		if err := rows.Scan(&dt, &itemID, &itemType, &itemName, &client, &method, &device, &dur, &rowID, &remote); err != nil {
			return nil, err
		}
		hhmm := ""
		if parsed, ok := r.parseStoredDateTime(dt); ok {
			hhmm = parsed.Format("15:04")
		} else if len(dt) >= 16 {
			hhmm = dt[11:16]
		}
		out = append(out, map[string]any{
			"Time":          hhmm,
			"Id":            itemID,
			"Name":          itemName,
			"Type":          itemType,
			"Client":        client,
			"Method":        method,
			"Device":        device,
			"Duration":      strconv.Itoa(dur),
			"RowId":         strconv.FormatInt(rowID, 10),
			"RemoteAddress": remote,
		})
	}
	return out, rows.Err()
}

type UserReportRow struct {
	LatestDate time.Time
	UserID     string
	TotalCount int
	TotalTime  int
	ItemName   string
	ClientName string // 对齐 Emby：原版 GetUserReport 此字段实际存放最后播放的 DeviceName
	ItemID     string
}

// GetUserReport 汇总各用户在时间窗内的最后活跃、总次数与总净时长（user_activity）。
func (r *Repo) GetUserReport(ctx context.Context, days int, endDate time.Time, ignoreShorter int) ([]UserReportRow, error) {
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	conds := []string{`DateCreated >= ?`, `DateCreated <= ?`, excludeIgnoredCond}
	args := []any{startStr, endStr}
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	where := strings.Join(conds, " AND ")
	q := `SELECT CAST(x.latest_date AS TEXT), x.UserId, x.play_count, x.total_dur, y.ItemName, y.DeviceName, y.ItemId
	        FROM (
	            SELECT MAX(DateCreated) AS latest_date, MAX(rowid) AS latest_row, UserId,
	                   COUNT(1) AS play_count, SUM(MAX(PlayDuration - PauseDuration, 0)) AS total_dur
	              FROM PlaybackActivity
	             WHERE ` + where + `
	             GROUP BY UserId
	        ) AS x
	        JOIN PlaybackActivity AS y ON y.rowid = x.latest_row
	       ORDER BY x.latest_date DESC`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserReportRow{}
	for rows.Next() {
		var dtStr, uid, itemName, deviceName, itemID string
		var cnt, dur int
		if err := rows.Scan(&dtStr, &uid, &cnt, &dur, &itemName, &deviceName, &itemID); err != nil {
			return nil, err
		}
		latest, _ := r.parseStoredDateTime(dtStr)
		out = append(out, UserReportRow{
			LatestDate: latest,
			UserID:     uid,
			TotalCount: cnt,
			TotalTime:  dur,
			ItemName:   itemName,
			ClientName: deviceName,
			ItemID:     itemID,
		})
	}
	return out, rows.Err()
}

type PlaylistRow struct {
	Date          string
	Time          string
	UserID        string
	ItemName      string
	ItemID        string
	ItemType      string
	Duration      int
	RemoteAddress string
	ClientName    string
	DeviceName    string
	Method        string
	RowID         int64
}

// GetUserPlaylistReport 播放流水列表（支持筛选、通配符 * 与按日按片聚合）。
func (r *Repo) GetUserPlaylistReport(ctx context.Context, days int, endDate time.Time, userIDs []string, filterName string, aggregate bool, types []string, ignoreShorter int) ([]PlaylistRow, error) {
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	conds := []string{`DateCreated >= ?`, `DateCreated <= ?`}
	args := []any{startStr, endStr}
	if len(userIDs) > 0 {
		appendUserMatchFilter(&conds, &args, userIDs)
	} else {
		conds = append(conds, excludeIgnoredCond)
	}
	appendTypeFilter(&conds, &args, types)
	if fn := strings.TrimSpace(filterName); fn != "" {
		pat := strings.ReplaceAll(fn, "*", "%")
		if !strings.Contains(pat, "%") {
			pat = "%" + pat + "%"
		}
		conds = append(conds, `ItemName LIKE ?`)
		args = append(args, pat)
	}
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}

	var q string
	if aggregate {
		q = `SELECT substr(DateCreated, 1, 10) AS PlayDate,
		            MIN(substr(DateCreated, 12, 8)) AS PlayTime,
		            UserId, ItemName, ItemId, ItemType,
		            SUM(MAX(PlayDuration - PauseDuration, 0)) AS Duration,
		            MAX(COALESCE(RemoteAddress, '')) AS RemoteAddress,
		            MAX(COALESCE(ClientName, '')) AS ClientName,
		            MAX(COALESCE(DeviceName, '')) AS DeviceName,
		            MAX(COALESCE(PlaybackMethod, '')) AS PlaybackMethod,
		            MAX(rowid) AS RowId
		       FROM PlaybackActivity
		      WHERE ` + strings.Join(conds, " AND ") + `
		      GROUP BY PlayDate, UserId, ItemName, ItemId, ItemType
		      ORDER BY PlayDate DESC, PlayTime DESC
		      LIMIT 5000`
	} else {
		q = `SELECT substr(DateCreated, 1, 10) AS PlayDate,
		            substr(DateCreated, 12, 8) AS PlayTime,
		            UserId, ItemName, ItemId, ItemType,
		            MAX(PlayDuration - PauseDuration, 0) AS Duration,
		            COALESCE(RemoteAddress, ''), COALESCE(ClientName, ''), COALESCE(DeviceName, ''), COALESCE(PlaybackMethod, ''),
		            rowid
		       FROM PlaybackActivity
		      WHERE ` + strings.Join(conds, " AND ") + `
		      ORDER BY PlayDate DESC, PlayTime DESC
		      LIMIT 5000`
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlaylistRow{}
	for rows.Next() {
		var row PlaylistRow
		if err := rows.Scan(&row.Date, &row.Time, &row.UserID, &row.ItemName, &row.ItemID, &row.ItemType,
			&row.Duration, &row.RemoteAddress, &row.ClientName, &row.DeviceName, &row.Method, &row.RowID); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// GetHourlyUsageReport 按 7 天 × 24 小时拆分跨小时播放时长（返回 0-00 .. 6-23 映射）。
func (r *Repo) GetHourlyUsageReport(ctx context.Context, userIDs []string, days int, endDate time.Time, types []string, ignoreShorter int) (map[string]int, error) {
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	conds := []string{`DateCreated >= ?`, `DateCreated <= ?`, excludeIgnoredCond}
	args := []any{startStr, endStr}
	appendUserMatchFilter(&conds, &args, userIDs)
	appendTypeFilter(&conds, &args, types)
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT CAST(DateCreated AS TEXT), MAX(PlayDuration - PauseDuration, 0) FROM PlaybackActivity WHERE ` + strings.Join(conds, " AND ")
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	report := make(map[string]int, 168)
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			report[fmt.Sprintf("%d-%02d", d, h)] = 0
		}
	}
	for rows.Next() {
		var dtStr string
		var dur int
		if err := rows.Scan(&dtStr, &dur); err != nil {
			return nil, err
		}
		if dur <= 0 {
			continue
		}
		t, ok := r.parseStoredDateTime(dtStr)
		if !ok {
			continue
		}
		// 防止极端损坏数据导致死循环（单次播放上限 7 天）
		if dur > 7*86400 {
			dur = 7 * 86400
		}
		secLeft := 3600 - (t.Minute()*60 + t.Second())
		for dur > 0 {
			key := fmt.Sprintf("%d-%02d", int(t.Weekday()), t.Hour())
			if dur > secLeft {
				report[key] += secLeft
				dur -= secLeft
			} else {
				report[key] += dur
				dur = 0
			}
			secLeft = 3600
			t = t.Add(time.Hour)
		}
	}
	return report, rows.Err()
}

type BreakdownItem struct {
	Label string `json:"label"`
	Count int    `json:"count"`
	Time  int    `json:"time"`
}

var allowedBreakdownCols = map[string]string{
	"userid":         "UserId",
	"itemtype":       "ItemType",
	"playbackmethod": "PlaybackMethod",
	"clientname":     "ClientName",
	"devicename":     "DeviceName",
}

// GetBreakdownReport 5 类通用维度汇总（白名单校验列名，杜绝原版 Emby SQL 注入漏洞）。
func (r *Repo) GetBreakdownReport(ctx context.Context, userIDs []string, days int, endDate time.Time, breakdownType string, ignoreShorter int) ([]BreakdownItem, error) {
	col, ok := allowedBreakdownCols[strings.ToLower(strings.TrimSpace(breakdownType))]
	if !ok {
		return nil, fmt.Errorf("不支持的维度类型: %s", breakdownType)
	}
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	conds := []string{`DateCreated >= ?`, `DateCreated <= ?`, excludeIgnoredCond}
	args := []any{startStr, endStr}
	appendUserMatchFilter(&conds, &args, userIDs)
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT COALESCE(NULLIF(` + col + `, ''), 'unknown'), COUNT(1), SUM(MAX(PlayDuration - PauseDuration, 0))
	        FROM PlaybackActivity
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY COALESCE(NULLIF(` + col + `, ''), 'unknown')
	       ORDER BY 3 DESC, 2 DESC`
	return r.scanBreakdown(ctx, q, args)
}

func (r *Repo) GetTvShowsReport(ctx context.Context, userIDs []string, days int, endDate time.Time, ignoreShorter int) ([]BreakdownItem, error) {
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	conds := []string{`ItemType = 'Episode'`, `DateCreated >= ?`, `DateCreated <= ?`, excludeIgnoredCond}
	args := []any{startStr, endStr}
	appendUserMatchFilter(&conds, &args, userIDs)
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	// 优先取 ItemName 中 " - " 之前的剧名，不含分隔符时保留原名
	q := `SELECT CASE WHEN instr(ItemName, ' - ') > 0 THEN substr(ItemName, 1, instr(ItemName, ' - ') - 1) ELSE ItemName END AS name,
	             COUNT(1), SUM(MAX(PlayDuration - PauseDuration, 0))
	        FROM PlaybackActivity
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY name
	       ORDER BY 3 DESC, 2 DESC`
	return r.scanBreakdown(ctx, q, args)
}

func (r *Repo) GetMoviesReport(ctx context.Context, userIDs []string, days int, endDate time.Time, ignoreShorter int) ([]BreakdownItem, error) {
	startStr, endStr, _, _ := dateRangeBounds(days, endDate)
	conds := []string{`ItemType = 'Movie'`, `DateCreated >= ?`, `DateCreated <= ?`, excludeIgnoredCond}
	args := []any{startStr, endStr}
	appendUserMatchFilter(&conds, &args, userIDs)
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT COALESCE(NULLIF(ItemName, ''), 'Unknown'), COUNT(1), SUM(MAX(PlayDuration - PauseDuration, 0))
	        FROM PlaybackActivity
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY COALESCE(NULLIF(ItemName, ''), 'Unknown')
	       ORDER BY 3 DESC, 2 DESC`
	return r.scanBreakdown(ctx, q, args)
}

func (r *Repo) scanBreakdown(ctx context.Context, q string, args []any) ([]BreakdownItem, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BreakdownItem{}
	for rows.Next() {
		var it BreakdownItem
		if err := rows.Scan(&it.Label, &it.Count, &it.Time); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ───── 自定义 SQL（默认使用 SQLite 只读连接）─────

type CustomQueryResult struct {
	Columns []string   `json:"colums"` // 严格保留 Emby 原版拼写 "colums" 兼容第三方客户端
	Results [][]string `json:"results"`
	Message string     `json:"message"`
}

func isLikelyReadQuery(sqlText string) bool {
	s := strings.TrimSpace(sqlText)
	// 去除前导单行/多行注释
	for {
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[idx+1:])
				continue
			}
			return false
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s, "*/"); idx >= 0 {
				s = strings.TrimSpace(s[idx+2:])
				continue
			}
			return false
		}
		break
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	first := strings.ToUpper(fields[0])
	return first == "SELECT" || first == "WITH" || first == "EXPLAIN" || first == "PRAGMA"
}

func (r *Repo) RunCustomQuery(ctx context.Context, query string, allowWrite bool) CustomQueryResult {
	res := CustomQueryResult{Columns: []string{}, Results: [][]string{}}
	q := strings.TrimSpace(query)
	if q == "" {
		res.Message = "SQL 语句不能为空"
		return res
	}
	upper := strings.ToUpper(q)
	if strings.Contains(upper, "ATTACH ") || strings.Contains(upper, "DETACH ") {
		res.Message = "出于安全限制，不允许执行 ATTACH / DETACH 语句"
		return res
	}

	// 只读模式下强制走 mode=ro + query_only=ON 连接，底层彻底封禁任何写/删
	if !allowWrite {
		if !isLikelyReadQuery(q) {
			res.Message = "当前处于安全只读模式，仅允许 SELECT / WITH / EXPLAIN / PRAGMA 只读查询。如需执行写/删语句，请在 NovaEmby「插件管理 → 播放历史统计 → 配置」中开启“允许自定义 SQL 执行写/删语句”。"
			return res
		}
		return r.execQueryRows(ctx, r.roDB, q)
	}

	// 开启写入权限时：如果是查询走 QueryContext，否则走 ExecContext 返回影响行数
	if isLikelyReadQuery(q) {
		return r.execQueryRows(ctx, r.db, q)
	}
	execRes, err := r.db.ExecContext(ctx, q)
	if err != nil {
		res.Message = "执行 SQL 失败：" + err.Error()
		return res
	}
	affected, _ := execRes.RowsAffected()
	res.Message = fmt.Sprintf("语句已执行，未返回结果集。受影响行数：%d", affected)
	return res
}

func (r *Repo) execQueryRows(ctx context.Context, db *sql.DB, q string) CustomQueryResult {
	res := CustomQueryResult{Columns: []string{}, Results: [][]string{}}
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		res.Message = "执行 SQL 失败：" + err.Error()
		return res
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		res.Message = "读取结果列失败：" + err.Error()
		return res
	}
	res.Columns = cols
	const maxRows = 10000
	scanVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range scanVals {
		scanPtrs[i] = &scanVals[i]
	}
	truncated := false
	for rows.Next() {
		if len(res.Results) >= maxRows {
			truncated = true
			break
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			res.Message = "读取行数据失败：" + err.Error()
			return res
		}
		row := make([]string, len(cols))
		for i, v := range scanVals {
			switch tv := v.(type) {
			case nil:
				row[i] = ""
			case []byte:
				row[i] = string(tv)
			case time.Time:
				row[i] = tv.Format("2006-01-02 15:04:05")
			default:
				row[i] = fmt.Sprint(tv)
			}
		}
		res.Results = append(res.Results, row)
	}
	if err := rows.Err(); err != nil {
		res.Message = "遍历结果失败：" + err.Error()
		return res
	}
	if truncated {
		res.Message = fmt.Sprintf("结果已截断至前 %d 行", maxRows)
	} else if len(res.Columns) == 0 && len(res.Results) == 0 {
		res.Message = "语句已执行，未返回结果集。"
	}
	return res
}

// ───── TSV 备份与导入（Emby 100% 格式兼容）─────

func (r *Repo) ExportTSV(ctx context.Context) (string, int, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT CAST(DateCreated AS TEXT), COALESCE(UserId,''), COALESCE(ItemId,''), COALESCE(ItemType,''), COALESCE(ItemName,''),
		        COALESCE(PlaybackMethod,''), COALESCE(ClientName,''), COALESCE(DeviceName,''),
		        COALESCE(PlayDuration,0), COALESCE(PauseDuration,0), COALESCE(RemoteAddress,''), COALESCE(TranscodeReasons,'')
		   FROM PlaybackActivity ORDER BY DateCreated ASC`)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	var sb strings.Builder
	count := 0
	cleanField := func(s string) string {
		s = strings.ReplaceAll(s, "\t", " ")
		s = strings.ReplaceAll(s, "\r", " ")
		s = strings.ReplaceAll(s, "\n", " ")
		return s
	}
	for rows.Next() {
		var dt, uid, iid, itype, iname, method, client, device, remote, reasons string
		var playDur, pauseDur int
		if err := rows.Scan(&dt, &uid, &iid, &itype, &iname, &method, &client, &device, &playDur, &pauseDur, &remote, &reasons); err != nil {
			return "", 0, err
		}
		sb.WriteString(cleanField(dt))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(uid))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(iid))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(itype))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(iname))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(method))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(client))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(device))
		sb.WriteByte('\t')
		sb.WriteString(strconv.Itoa(playDur))
		sb.WriteByte('\t')
		sb.WriteString(strconv.Itoa(pauseDur))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(remote))
		sb.WriteByte('\t')
		sb.WriteString(cleanField(reasons))
		sb.WriteByte('\n')
		count++
	}
	return sb.String(), count, rows.Err()
}

// ImportTSV 增量导入 Emby Playback Reporting 的 .tsv 备份（按 DateCreated+UserId+ItemId 去重，不中断后续行）。
func (r *Repo) ImportTSV(ctx context.Context, data string) (imported int, skipped int, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	checkStmt, err := tx.PrepareContext(ctx, `SELECT 1 FROM PlaybackActivity WHERE DateCreated = ? AND UserId = ? AND ItemId = ? LIMIT 1`)
	if err != nil {
		return 0, 0, err
	}
	defer checkStmt.Close()

	insStmt, err := tx.PrepareContext(ctx, `INSERT INTO PlaybackActivity (
		DateCreated, UserId, ItemId, ItemType, ItemName,
		PlaybackMethod, ClientName, DeviceName,
		PlayDuration, PauseDuration, RemoteAddress, TranscodeReasons
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, 0, err
	}
	defer insStmt.Close()

	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		toks := strings.Split(line, "\t")
		if len(toks) < 10 {
			skipped++
			continue
		}
		dt := strings.TrimSpace(toks[0])
		if strings.EqualFold(dt, "DateCreated") {
			continue // 跳过可能带有的表头
		}
		if parsed, ok := r.parseStoredDateTime(dt); ok {
			dt = r.formatDateTime(parsed)
		}
		uid := normalizeUUIDKey(toks[1])
		iid := strings.TrimSpace(toks[2])
		itype := strings.TrimSpace(toks[3])
		iname := toks[4]
		method := strings.TrimSpace(toks[5])
		if method == "" {
			method = "DirectPlay"
		}
		client := toks[6]
		device := toks[7]
		playDur, _ := strconv.Atoi(strings.TrimSpace(toks[8]))
		pauseDur, _ := strconv.Atoi(strings.TrimSpace(toks[9]))
		remote := ""
		if len(toks) > 10 {
			remote = strings.TrimSpace(toks[10])
		}
		reasons := ""
		if len(toks) > 11 {
			reasons = strings.TrimSpace(toks[11])
		}

		var exists int
		err := checkStmt.QueryRowContext(ctx, dt, uid, iid).Scan(&exists)
		if err == nil {
			skipped++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return imported, skipped, err
		}
		if _, err := insStmt.ExecContext(ctx, dt, uid, iid, itype, iname, method, client, device, playDur, pauseDur, remote, reasons); err != nil {
			return imported, skipped, err
		}
		imported++
	}
	if err := sc.Err(); err != nil {
		return imported, skipped, err
	}
	if err := tx.Commit(); err != nil {
		return 0, skipped, err
	}
	return imported, skipped, nil
}

// ImportLegacyJSONL 导入旧版 playback-history 插件的 history.jsonl（按 DateCreated+UserId+ItemId 去重）。
func (r *Repo) ImportLegacyJSONL(ctx context.Context, data string, mapUser func(id, name string) string) (imported int, skipped int, err error) {
	type legacyRecord struct {
		ID            string     `json:"id"`
		UserID        string     `json:"userId"`
		UserName      string     `json:"userName"`
		ItemID        string     `json:"itemId"`
		ItemName      string     `json:"itemName"`
		ItemType      string     `json:"itemType"`
		SeriesID      string     `json:"seriesId"`
		SeriesName    string     `json:"seriesName"`
		SeasonNumber  *int       `json:"seasonNumber"`
		EpisodeNumber *int       `json:"episodeNumber"`
		StartedAt     time.Time  `json:"startedAt"`
		LastEventAt   time.Time  `json:"lastEventAt"`
		EndedAt       *time.Time `json:"endedAt"`
		DeviceName    string     `json:"deviceName"`
		Client        string     `json:"client"`
		PlayMethod    string     `json:"playMethod"`
	}
	type legacyOp struct {
		Op     string        `json:"op"`
		ID     string        `json:"id"`
		Record *legacyRecord `json:"record"`
	}

	records := map[string]legacyRecord{}
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var op legacyOp
		if json.Unmarshal([]byte(line), &op) != nil {
			skipped++
			continue
		}
		switch op.Op {
		case "put":
			if op.Record != nil && op.Record.ID != "" {
				records[op.Record.ID] = *op.Record
			}
		case "delete":
			delete(records, op.ID)
		}
	}
	if err := sc.Err(); err != nil {
		return 0, skipped, err
	}
	list := make([]legacyRecord, 0, len(records))
	for _, rec := range records {
		list = append(list, rec)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].StartedAt.Before(list[j].StartedAt) })

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, skipped, err
	}
	defer tx.Rollback()

	checkStmt, err := tx.PrepareContext(ctx, `SELECT 1 FROM PlaybackActivity WHERE DateCreated = ? AND UserId = ? AND ItemId = ? LIMIT 1`)
	if err != nil {
		return 0, skipped, err
	}
	defer checkStmt.Close()
	insStmt, err := tx.PrepareContext(ctx, `INSERT INTO PlaybackActivity (
		DateCreated, UserId, ItemId, ItemType, ItemName,
		PlaybackMethod, ClientName, DeviceName,
		PlayDuration, PauseDuration, RemoteAddress, TranscodeReasons
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, skipped, err
	}
	defer insStmt.Close()

	for _, rec := range list {
		if rec.StartedAt.IsZero() || rec.ItemID == "" {
			skipped++
			continue
		}
		end := rec.LastEventAt
		if rec.EndedAt != nil && !rec.EndedAt.IsZero() {
			end = *rec.EndedAt
		}
		dur := int(end.Sub(rec.StartedAt).Seconds())
		if dur < 0 {
			dur = 0
		}
		dt := r.formatDateTime(rec.StartedAt)
		uid := normalizeUUIDKey(rec.UserID)
		if mapUser != nil {
			if mapped := mapUser(rec.UserID, rec.UserName); mapped != "" {
				uid = mapped
			}
		}
		itemName := formatEmbyItemName(rec.ItemType, rec.ItemName, rec.SeriesName, rec.SeasonNumber, rec.EpisodeNumber)
		method := strings.TrimSpace(rec.PlayMethod)
		if method == "" {
			method = "DirectPlay"
		}
		var exists int
		err := checkStmt.QueryRowContext(ctx, dt, uid, rec.ItemID).Scan(&exists)
		if err == nil {
			skipped++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return imported, skipped, err
		}
		if _, err := insStmt.ExecContext(ctx, dt, uid, rec.ItemID, rec.ItemType, itemName, method, rec.Client, rec.DeviceName, dur, 0, "", ""); err != nil {
			return imported, skipped, err
		}
		if rec.SeriesID != "" {
			_, _ = tx.ExecContext(ctx,
				`INSERT INTO ItemSeriesMap (ItemId, SeriesId, SeriesName, UpdatedAt) VALUES (?, ?, ?, ?)
				 ON CONFLICT(ItemId) DO UPDATE SET SeriesId = excluded.SeriesId, SeriesName = excluded.SeriesName, UpdatedAt = excluded.UpdatedAt`,
				rec.ItemID, rec.SeriesID, rec.SeriesName, time.Now().Unix())
		}
		imported++
	}
	if err := tx.Commit(); err != nil {
		return 0, skipped, err
	}
	return imported, skipped, nil
}

// ───── 热门动态媒体库排序与通知查询 ─────

type PopularItemRow struct {
	ItemID       string
	SeriesID     string
	ItemType     string
	DistinctUser int
	PlayCount    int
	TotalDur     int
	LatestDate   string
}

// QueryPopularForDynamicLib 按 Emby TaskCreatePlaylists 相同热度逻辑查询热门条目。
// ruleType: "movies" -> Movie；"tvshows" -> Episode（聚合到 SeriesID）；"mixed" -> Movie + Episode(SeriesID)。
func (r *Repo) QueryPopularForDynamicLib(ctx context.Context, ruleType string, days, limit, ignoreShorter int) ([]PopularItemRow, error) {
	if days <= 0 {
		days = 30
	}
	if limit <= 0 {
		limit = 20
	}
	cutoff := r.formatDateTime(r.now().AddDate(0, 0, -days))
	conds := []string{`p.DateCreated >= ?`, `lower(replace(COALESCE(p.UserId, ''), '-', '')) NOT IN (SELECT lower(replace(UserId, '-', '')) FROM UserList)`}
	args := []any{cutoff}
	switch strings.ToLower(strings.TrimSpace(ruleType)) {
	case "movies", "movie":
		conds = append(conds, `p.ItemType = 'Movie'`)
	case "tvshows", "series", "episode":
		conds = append(conds, `p.ItemType = 'Episode'`)
	default:
		conds = append(conds, `p.ItemType IN ('Movie', 'Episode')`)
	}
	if ignoreShorter > 0 {
		conds = append(conds, `(p.PlayDuration - p.PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT p.ItemId, COALESCE(m.SeriesId, ''), p.ItemType,
	             COUNT(DISTINCT p.UserId) AS uniq_users,
	             COUNT(1) AS play_count,
	             SUM(MAX(p.PlayDuration - p.PauseDuration, 0)) AS total_dur,
	             MAX(p.DateCreated) AS latest_dt
	        FROM PlaybackActivity p
	        LEFT JOIN ItemSeriesMap m ON m.ItemId = p.ItemId
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY p.ItemId, m.SeriesId, p.ItemType
	       ORDER BY uniq_users DESC, play_count DESC, latest_dt DESC
	       LIMIT ?`
	args = append(args, limit*5) // 为剧集多集归并留足余量
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PopularItemRow{}
	for rows.Next() {
		var it PopularItemRow
		if err := rows.Scan(&it.ItemID, &it.SeriesID, &it.ItemType, &it.DistinctUser, &it.PlayCount, &it.TotalDur, &it.LatestDate); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

type LeaderboardSourceRow struct {
	ItemID      string
	SeriesID    string
	SeriesName  string
	ItemType    string
	ItemName    string
	UserID      string
	PlayCount   int
	DurationSec int
}

// QueryLeaderboardRows 按严格时间区间 [start, end) 聚合每个 (条目, 用户) 的播放次数与净时长，
// 供排行榜精确计算去重观众人数（含分集归并至剧集后的去重观众数）。
func (r *Repo) QueryLeaderboardRows(ctx context.Context, start, end time.Time, ignoreShorter int) ([]LeaderboardSourceRow, error) {
	conds := []string{
		`p.DateCreated >= ?`,
		`p.DateCreated < ?`,
		`lower(replace(COALESCE(p.UserId, ''), '-', '')) NOT IN (SELECT lower(replace(UserId, '-', '')) FROM UserList)`,
	}
	args := []any{r.formatDateTime(start), r.formatDateTime(end)}
	if ignoreShorter > 0 {
		conds = append(conds, `(p.PlayDuration - p.PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT COALESCE(p.ItemId, ''),
	             COALESCE(m.SeriesId, ''),
	             COALESCE(m.SeriesName, ''),
	             COALESCE(p.ItemType, ''),
	             COALESCE(p.ItemName, ''),
	             COALESCE(p.UserId, ''),
	             COUNT(1),
	             SUM(MAX(p.PlayDuration - p.PauseDuration, 0))
	        FROM PlaybackActivity p
	        LEFT JOIN ItemSeriesMap m ON m.ItemId = p.ItemId
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY p.ItemId, m.SeriesId, m.SeriesName, p.ItemType, p.ItemName, p.UserId`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LeaderboardSourceRow, 0)
	for rows.Next() {
		var row LeaderboardSourceRow
		if err := rows.Scan(&row.ItemID, &row.SeriesID, &row.SeriesName, &row.ItemType, &row.ItemName, &row.UserID, &row.PlayCount, &row.DurationSec); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

type ActivityDigestRow struct {
	UserID   string
	ItemType string
	ItemName string
	PlayTime int
}

// QueryActivitySince 查询某时间点以来的用户活跃汇总（用于定时汇报）。
func (r *Repo) QueryActivitySince(ctx context.Context, since time.Time, ignoreShorter int) ([]ActivityDigestRow, error) {
	conds := []string{`DateCreated > ?`, excludeIgnoredCond}
	args := []any{r.formatDateTime(since)}
	if ignoreShorter > 0 {
		conds = append(conds, `(PlayDuration - PauseDuration) > ?`)
		args = append(args, ignoreShorter)
	}
	q := `SELECT UserId, ItemType, ItemName, SUM(MAX(PlayDuration - PauseDuration, 0)) AS PlayTime
	        FROM PlaybackActivity
	       WHERE ` + strings.Join(conds, " AND ") + `
	       GROUP BY UserId, ItemType, ItemName
	       ORDER BY UserId ASC, PlayTime DESC`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivityDigestRow{}
	for rows.Next() {
		var row ActivityDigestRow
		if err := rows.Scan(&row.UserID, &row.ItemType, &row.ItemName, &row.PlayTime); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ───── 新片入库通知缓存（NewMediaBuffer）─────

func (r *Repo) AddNewMedia(ctx context.Context, rec NewMediaRecord) error {
	// 防止同一条目短时间内重复刮削入队
	var exists int
	err := r.db.QueryRowContext(ctx, `SELECT 1 FROM NewMediaBuffer WHERE ItemId = ? AND AddedAt >= ? LIMIT 1`,
		rec.ItemID, rec.AddedAt-3600).Scan(&exists)
	if err == nil {
		return nil
	}
	_, err = r.db.ExecContext(ctx,
		`INSERT INTO NewMediaBuffer (ItemId, ItemType, Name, SeriesName, SeasonNum, EpisodeNum, Year, LibraryId, LibraryName, AddedAt)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ItemID, rec.ItemType, rec.Name, rec.SeriesName, rec.SeasonNum, rec.EpisodeNum, rec.Year, rec.LibraryID, rec.LibraryName, rec.AddedAt)
	// 上限保护：保留最近 5000 条
	_, _ = r.db.ExecContext(ctx, `DELETE FROM NewMediaBuffer WHERE Id NOT IN (SELECT Id FROM NewMediaBuffer ORDER BY Id DESC LIMIT 5000)`)
	return err
}

func (r *Repo) DrainNewMediaSince(ctx context.Context, sinceUnix int64) ([]NewMediaRecord, int64, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT Id, ItemId, ItemType, Name, SeriesName, SeasonNum, EpisodeNum, Year, LibraryId, LibraryName, AddedAt
		   FROM NewMediaBuffer
		  WHERE AddedAt > ?
		  ORDER BY LibraryName ASC, AddedAt DESC`, sinceUnix)
	if err != nil {
		return nil, sinceUnix, err
	}
	defer rows.Close()
	out := []NewMediaRecord{}
	maxAt := sinceUnix
	for rows.Next() {
		var rec NewMediaRecord
		if err := rows.Scan(&rec.ID, &rec.ItemID, &rec.ItemType, &rec.Name, &rec.SeriesName, &rec.SeasonNum, &rec.EpisodeNum,
			&rec.Year, &rec.LibraryID, &rec.LibraryName, &rec.AddedAt); err != nil {
			return nil, sinceUnix, err
		}
		if rec.AddedAt > maxAt {
			maxAt = rec.AddedAt
		}
		out = append(out, rec)
	}
	return out, maxAt, rows.Err()
}

func (r *Repo) PruneNewMediaBefore(ctx context.Context, beforeUnix int64) {
	_, _ = r.db.ExecContext(ctx, `DELETE FROM NewMediaBuffer WHERE AddedAt <= ?`, beforeUnix)
}

// formatEmbyItemName 与 Emby Playback Reporting 一致的条目名称格式：
// Episode -> "SeriesName - sXXeYY - EpisodeName"，其余 -> Name。
func formatEmbyItemName(itemType, name, seriesName string, seasonNum, episodeNum *int) string {
	if strings.EqualFold(itemType, "Episode") && strings.TrimSpace(seriesName) != "" {
		sn, en := 0, 0
		if seasonNum != nil {
			sn = *seasonNum
		}
		if episodeNum != nil {
			en = *episodeNum
		}
		return fmt.Sprintf("%s - s%02de%02d - %s", strings.TrimSpace(seriesName), sn, en, strings.TrimSpace(name))
	}
	if strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return "Unknown"
}
