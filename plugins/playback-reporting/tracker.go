package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

// 对应 NovaEmby contracts.PlayingSession 与 PlaybackEvent 的 JSON 结构（PascalCase，防 garble 混淆）。
type playingSessionEvent struct {
	SessionID     string    `json:"SessionID"`
	UserID        string    `json:"UserID"`
	EmbyUserID    string    `json:"EmbyUserID"`
	UserName      string    `json:"UserName"`
	DeviceID      string    `json:"DeviceID"`
	DeviceName    string    `json:"DeviceName"`
	Client        string    `json:"Client"`
	Version       string    `json:"Version"`
	RemoteAddr    string    `json:"RemoteAddr"`
	ItemID        int64     `json:"ItemID"`
	SeriesID      int64     `json:"SeriesID"`
	MediaSourceID string    `json:"MediaSourceID"`
	PlaySessionID string    `json:"PlaySessionID"`
	PlayMethod    string    `json:"PlayMethod"`
	PositionTicks int64     `json:"PositionTicks"`
	RuntimeTicks  int64     `json:"RuntimeTicks"`
	IsPaused      bool      `json:"IsPaused"`
	StartedAt     time.Time `json:"StartedAt"`
	LastReportAt  time.Time `json:"LastReportAt"`
}

type playbackEventPayload struct {
	Session            playingSessionEvent `json:"Session"`
	ItemType           string              `json:"ItemType"`
	ItemName           string              `json:"ItemName"`
	At                 time.Time           `json:"At"`
	PlayedToCompletion bool                `json:"PlayedToCompletion"`
	TimedOut           bool                `json:"TimedOut"`
}

type metadataItemReadyPayload struct {
	ItemID    int64     `json:"ItemID"`
	SeriesID  int64     `json:"SeriesID"`
	LibraryID int64     `json:"LibraryID"`
	Type      string    `json:"Type"`
	Name      string    `json:"Name"`
	At        time.Time `json:"At"`
}

type activePlaySession struct {
	rowID         int64
	sessionKey    string
	dateCreated   time.Time
	userID        string // Emby 32 位公开 ID
	itemID        string
	seriesID      string
	itemType      string
	itemName      string
	method        string
	clientName    string
	deviceName    string
	remoteAddr    string
	isPaused      bool
	pausedAt      time.Time
	pausedSeconds int
	lastEventAt   time.Time
	lastFlushAt   time.Time
	enriched      bool
}

func (s *activePlaySession) calcDurations(at time.Time) (playDur int, pauseDur int) {
	if at.Before(s.dateCreated) {
		at = s.dateCreated
	}
	playDur = int(at.Sub(s.dateCreated).Seconds())
	if playDur < 0 {
		playDur = 0
	}
	pauseDur = s.pausedSeconds
	if s.isPaused && !s.pausedAt.IsZero() && at.After(s.pausedAt) {
		pauseDur += int(at.Sub(s.pausedAt).Seconds())
	}
	if pauseDur > playDur {
		pauseDur = playDur
	}
	return playDur, pauseDur
}

type playbackTracker struct {
	mu       sync.Mutex
	sessions map[string]*activePlaySession // key = sessionID|itemID
	repo     *Repo
	users    *userCache
}

func newPlaybackTracker(repo *Repo, users *userCache) *playbackTracker {
	return &playbackTracker{
		sessions: map[string]*activePlaySession{},
		repo:     repo,
		users:    users,
	}
}

func trackerKey(sessID string, itemID int64) string {
	return sessID + "|" + strconv.FormatInt(itemID, 10)
}

func (t *playbackTracker) handleEvent(h *sdk.Host, ev sdk.Event) {
	switch ev.Name {
	case "user.created", "user.updated", "user.deleted":
		t.users.invalidate()
		return
	case "metadata.item_ready":
		t.handleMetadataReady(h, ev)
		return
	case "playback.started", "playback.progress", "playback.paused", "playback.stopped":
	default:
		return
	}

	var p playbackEventPayload
	if err := ev.Decode(&p); err != nil {
		return
	}
	if p.Session.ItemID <= 0 {
		return
	}
	at := p.At
	if at.IsZero() {
		at = t.repo.now()
	}
	at = at.In(t.repo.zone)

	switch ev.Name {
	case "playback.started":
		t.onStarted(h, p, at)
	case "playback.progress":
		t.onProgress(h, p, at)
	case "playback.paused":
		t.onPaused(h, p, at)
	case "playback.stopped":
		t.onStopped(h, p, at)
	}
}

func (t *playbackTracker) resolveUserID(h *sdk.Host, s playingSessionEvent) string {
	if id := normalizeUUIDKey(s.EmbyUserID); id != "" {
		return id
	}
	if s.UserID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return t.users.canonicalUserID(ctx, h, s.UserID)
	}
	return ""
}

func (t *playbackTracker) resolveItemInfo(h *sdk.Host, itemID int64, fallbackType, fallbackName string, fallbackSeriesID int64) (itemType, itemName, seriesID, seriesName string, enriched bool) {
	itemType = strings.TrimSpace(fallbackType)
	itemName = strings.TrimSpace(fallbackName)
	if fallbackSeriesID > 0 {
		seriesID = strconv.FormatInt(fallbackSeriesID, 10)
	}
	if h == nil {
		return itemType, formatEmbyItemName(itemType, itemName, "", nil, nil), seriesID, "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	it, err := h.Item(ctx, strconv.FormatInt(itemID, 10))
	if err != nil || it == nil {
		return itemType, formatEmbyItemName(itemType, itemName, "", nil, nil), seriesID, "", false
	}
	if it.Type != "" {
		itemType = it.Type
	}
	if it.SeriesID != "" {
		seriesID = it.SeriesID
	}
	seriesName = it.SeriesName
	formatted := formatEmbyItemName(itemType, it.Name, it.SeriesName, it.SeasonNumber, it.EpisodeNumber)
	return itemType, formatted, seriesID, seriesName, true
}

func (t *playbackTracker) onStarted(h *sdk.Host, p playbackEventPayload, at time.Time) {
	key := trackerKey(p.Session.SessionID, p.Session.ItemID)
	method := strings.TrimSpace(p.Session.PlayMethod)
	if method == "" {
		method = "DirectPlay"
	}
	startAt := p.Session.StartedAt
	if startAt.IsZero() {
		startAt = at
	}
	startAt = startAt.In(t.repo.zone)

	t.mu.Lock()
	if existing, ok := t.sessions[key]; ok {
		existing.lastEventAt = at
		existing.method = method
		if p.Session.RemoteAddr != "" {
			existing.remoteAddr = p.Session.RemoteAddr
		}
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	uid := t.resolveUserID(h, p.Session)
	itemType, itemName, seriesID, seriesName, enriched := t.resolveItemInfo(h, p.Session.ItemID, p.ItemType, p.ItemName, p.Session.SeriesID)
	itemIDStr := strconv.FormatInt(p.Session.ItemID, 10)
	if seriesID != "" {
		t.repo.UpsertItemSeries(context.Background(), itemIDStr, seriesID, seriesName)
	}

	row := PlaybackActivityRow{
		DateCreated:      t.repo.formatDateTime(startAt),
		UserId:           uid,
		ItemId:           itemIDStr,
		ItemType:         itemType,
		ItemName:         itemName,
		PlaybackMethod:   method,
		ClientName:       strings.TrimSpace(p.Session.Client),
		DeviceName:       strings.TrimSpace(p.Session.DeviceName),
		PlayDuration:     0,
		PauseDuration:    0,
		RemoteAddress:    strings.TrimSpace(p.Session.RemoteAddr),
		TranscodeReasons: "",
	}
	rowID, err := t.repo.InsertActivity(context.Background(), row)
	if err != nil {
		if h != nil {
			h.Warn("写入播放记录失败", "error", err.Error())
		}
		return
	}

	sess := &activePlaySession{
		rowID:       rowID,
		sessionKey:  key,
		dateCreated: startAt,
		userID:      uid,
		itemID:      itemIDStr,
		seriesID:    seriesID,
		itemType:    itemType,
		itemName:    itemName,
		method:      method,
		clientName:  row.ClientName,
		deviceName:  row.DeviceName,
		remoteAddr:  row.RemoteAddress,
		isPaused:    p.Session.IsPaused,
		lastEventAt: at,
		lastFlushAt: at,
		enriched:    enriched,
	}
	if sess.isPaused {
		sess.pausedAt = at
	}

	t.mu.Lock()
	// 同一 session 切换了条目时先把之前的收尾
	for k, old := range t.sessions {
		if strings.HasPrefix(k, p.Session.SessionID+"|") && k != key {
			playDur, pauseDur := old.calcDurations(at)
			_ = t.repo.UpdateActivityDuration(context.Background(), old.rowID, playDur, pauseDur, old.itemName, old.method)
			delete(t.sessions, k)
		}
	}
	t.sessions[key] = sess
	t.mu.Unlock()
}

func (t *playbackTracker) onPaused(h *sdk.Host, p playbackEventPayload, at time.Time) {
	key := trackerKey(p.Session.SessionID, p.Session.ItemID)
	t.mu.Lock()
	sess := t.sessions[key]
	if sess == nil {
		t.mu.Unlock()
		t.onStarted(h, p, at)
		return
	}
	if p.Session.IsPaused {
		if !sess.isPaused {
			sess.isPaused = true
			sess.pausedAt = at
		}
	} else {
		if sess.isPaused && !sess.pausedAt.IsZero() && at.After(sess.pausedAt) {
			sess.pausedSeconds += int(at.Sub(sess.pausedAt).Seconds())
		}
		sess.isPaused = false
		sess.pausedAt = time.Time{}
	}
	sess.lastEventAt = at
	sess.lastFlushAt = at
	playDur, pauseDur := sess.calcDurations(at)
	rowID, itemName, method := sess.rowID, sess.itemName, sess.method
	t.mu.Unlock()

	_ = t.repo.UpdateActivityDuration(context.Background(), rowID, playDur, pauseDur, itemName, method)
}

func (t *playbackTracker) onProgress(h *sdk.Host, p playbackEventPayload, at time.Time) {
	key := trackerKey(p.Session.SessionID, p.Session.ItemID)
	t.mu.Lock()
	sess := t.sessions[key]
	if sess == nil {
		t.mu.Unlock()
		t.onStarted(h, p, at)
		return
	}
	if p.Session.PlayMethod != "" {
		sess.method = p.Session.PlayMethod
	}
	// 同步暂停状态兜底（防止客户端跳过 paused 事件）
	if p.Session.IsPaused && !sess.isPaused {
		sess.isPaused = true
		sess.pausedAt = at
	} else if !p.Session.IsPaused && sess.isPaused {
		if !sess.pausedAt.IsZero() && at.After(sess.pausedAt) {
			sess.pausedSeconds += int(at.Sub(sess.pausedAt).Seconds())
		}
		sess.isPaused = false
		sess.pausedAt = time.Time{}
	}
	sess.lastEventAt = at
	shouldFlush := at.Sub(sess.lastFlushAt) >= 15*time.Second
	var rowID int64
	var playDur, pauseDur int
	var itemName, method string
	if shouldFlush {
		sess.lastFlushAt = at
		playDur, pauseDur = sess.calcDurations(at)
		rowID, itemName, method = sess.rowID, sess.itemName, sess.method
	}
	t.mu.Unlock()

	if shouldFlush {
		_ = t.repo.UpdateActivityDuration(context.Background(), rowID, playDur, pauseDur, itemName, method)
	}
}

func (t *playbackTracker) onStopped(h *sdk.Host, p playbackEventPayload, at time.Time) {
	key := trackerKey(p.Session.SessionID, p.Session.ItemID)
	t.mu.Lock()
	sess := t.sessions[key]
	delete(t.sessions, key)
	t.mu.Unlock()

	if sess == nil {
		// 若插件刚启动错过了 started，但 stopped 携带了 StartedAt，则补录一条完整记录
		if !p.Session.StartedAt.IsZero() && at.After(p.Session.StartedAt) {
			uid := t.resolveUserID(h, p.Session)
			itemType, itemName, seriesID, seriesName, _ := t.resolveItemInfo(h, p.Session.ItemID, p.ItemType, p.ItemName, p.Session.SeriesID)
			itemIDStr := strconv.FormatInt(p.Session.ItemID, 10)
			if seriesID != "" {
				t.repo.UpsertItemSeries(context.Background(), itemIDStr, seriesID, seriesName)
			}
			method := strings.TrimSpace(p.Session.PlayMethod)
			if method == "" {
				method = "DirectPlay"
			}
			dur := int(at.Sub(p.Session.StartedAt).Seconds())
			if dur < 0 {
				dur = 0
			}
			_, _ = t.repo.InsertActivity(context.Background(), PlaybackActivityRow{
				DateCreated:    t.repo.formatDateTime(p.Session.StartedAt),
				UserId:         uid,
				ItemId:         itemIDStr,
				ItemType:       itemType,
				ItemName:       itemName,
				PlaybackMethod: method,
				ClientName:     strings.TrimSpace(p.Session.Client),
				DeviceName:     strings.TrimSpace(p.Session.DeviceName),
				PlayDuration:   dur,
				PauseDuration:  0,
				RemoteAddress:  strings.TrimSpace(p.Session.RemoteAddr),
			})
		}
		return
	}

	// 如果是超时停止，按最后一次上报时间计算，避免把 5 分钟空闲超时误计入播放时长
	endAt := at
	if p.TimedOut && !sess.lastEventAt.IsZero() && sess.lastEventAt.Before(at) {
		endAt = sess.lastEventAt
	}
	playDur, pauseDur := sess.calcDurations(endAt)
	_ = t.repo.UpdateActivityDuration(context.Background(), sess.rowID, playDur, pauseDur, sess.itemName, sess.method)
}

// flushAll 关闭前将所有仍在进行中的会话落盘。
func (t *playbackTracker) flushAll() {
	now := t.repo.now()
	t.mu.Lock()
	list := make([]*activePlaySession, 0, len(t.sessions))
	for k, s := range t.sessions {
		list = append(list, s)
		delete(t.sessions, k)
	}
	t.mu.Unlock()
	for _, s := range list {
		playDur, pauseDur := s.calcDurations(now)
		_ = t.repo.UpdateActivityDuration(context.Background(), s.rowID, playDur, pauseDur, s.itemName, s.method)
	}
}

// handleMetadataReady 记录新入库刮削完成的电影/分集/视频，供 NewMediaNotify 定时汇报汇总。
func (t *playbackTracker) handleMetadataReady(h *sdk.Host, ev sdk.Event) {
	var p metadataItemReadyPayload
	if err := ev.Decode(&p); err != nil || p.ItemID <= 0 {
		return
	}
	typ := strings.TrimSpace(p.Type)
	if !strings.EqualFold(typ, "Movie") && !strings.EqualFold(typ, "Episode") && !strings.EqualFold(typ, "Video") {
		return
	}
	at := p.At
	if at.IsZero() {
		at = t.repo.now()
	}
	rec := NewMediaRecord{
		ItemID:    strconv.FormatInt(p.ItemID, 10),
		ItemType:  typ,
		Name:      strings.TrimSpace(p.Name),
		LibraryID: strconv.FormatInt(p.LibraryID, 10),
		AddedAt:   at.Unix(),
	}
	if h != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if it, err := h.Item(ctx, rec.ItemID); err == nil && it != nil {
			if it.Name != "" {
				rec.Name = it.Name
			}
			rec.SeriesName = it.SeriesName
			rec.Year = it.Year
			if it.SeasonNumber != nil {
				rec.SeasonNum = *it.SeasonNumber
			}
			if it.EpisodeNumber != nil {
				rec.EpisodeNum = *it.EpisodeNumber
			}
			if it.SeriesID != "" {
				t.repo.UpsertItemSeries(ctx, rec.ItemID, it.SeriesID, it.SeriesName)
			}
		}
		if libs, err := h.BrowseItems(ctx, sdk.BrowseItemsRequest{Mode: "libraries", Limit: 200}); err == nil && libs != nil {
			for _, lib := range libs.Items {
				if lib.ID == rec.LibraryID {
					rec.LibraryName = lib.Name
					break
				}
			}
		}
	}
	if rec.LibraryName == "" {
		rec.LibraryName = fmt.Sprintf("媒体库 #%s", rec.LibraryID)
	}
	_ = t.repo.AddNewMedia(context.Background(), rec)
}
