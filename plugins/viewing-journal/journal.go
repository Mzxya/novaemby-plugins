package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

type identifier string

func (id identifier) String() string { return string(id) }

// The event API emits integer IDs. It may also supply string IDs, so avoid
// decoding them through float64, which can round a NovaEmby item ID.
func (id *identifier) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		*id = ""
		return nil
	}
	if len(raw) > 0 && raw[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		*id = identifier(strings.TrimSpace(value))
		return nil
	}
	var value int64
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*id = identifier(strconv.FormatInt(value, 10))
	return nil
}

func validIdentifier(value string) bool {
	if len(value) == 0 || len(value) > 160 || value == "0" {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

type playbackSession struct {
	UserID        identifier `json:"UserID"`
	UserName      string     `json:"UserName"`
	DeviceName    string     `json:"DeviceName"`
	Client        string     `json:"Client"`
	ItemID        identifier `json:"ItemID"`
	PlaySessionID identifier `json:"PlaySessionID"`
	PositionTicks *int64     `json:"PositionTicks"`
	RuntimeTicks  int64      `json:"RuntimeTicks"`
	IsPaused      *bool      `json:"IsPaused"`
}

type playbackEvent struct {
	Session            playbackSession `json:"Session"`
	ItemType           string          `json:"ItemType"`
	ItemName           string          `json:"ItemName"`
	PlayedToCompletion bool            `json:"PlayedToCompletion"`
	TimedOut           bool            `json:"TimedOut"`
	at                 time.Time
}

func readPlayback(event sdk.Event) (playbackEvent, error) {
	var playback playbackEvent
	if err := event.Decode(&playback); err != nil {
		return playback, fmt.Errorf("事件字段格式无法读取")
	}
	if !validIdentifier(playback.Session.UserID.String()) || !validIdentifier(playback.Session.ItemID.String()) {
		return playback, fmt.Errorf("事件缺少有效的 UserID 或 ItemID")
	}
	playback.at = event.At.UTC()
	if playback.at.Unix() <= 0 {
		return playback, fmt.Errorf("事件缺少有效时间")
	}
	return playback, nil
}

type sessionKey struct {
	User    string `json:"user"`
	Item    string `json:"item"`
	Session string `json:"session,omitempty"`
	Device  string `json:"device,omitempty"`
	Client  string `json:"client,omitempty"`
}

func (event playbackEvent) key() sessionKey {
	session := event.Session
	key := sessionKey{User: session.UserID.String(), Item: session.ItemID.String(), Session: session.PlaySessionID.String()}
	if key.Session == "" || key.Session == "0" {
		key.Session = ""
		key.Device = session.DeviceName
		key.Client = session.Client
	}
	return key
}

type viewingRow struct {
	ID                    string            `json:"id"`
	ItemID                string            `json:"itemId"`
	SeriesID              string            `json:"seriesId,omitempty"`
	SeriesName            string            `json:"seriesName,omitempty"`
	SeasonNumber          *int              `json:"seasonNumber,omitempty"`
	EpisodeNumber         *int              `json:"episodeNumber,omitempty"`
	Title                 string            `json:"title"`
	Kind                  string            `json:"kind"`
	UserID                string            `json:"userId"`
	UserName              string            `json:"userName"`
	Device                string            `json:"device"`
	Client                string            `json:"client"`
	PlaybackCity          string            `json:"playbackCity,omitempty"`
	NextEmby              *nextEmbyPlayback `json:"nextEmby,omitempty"`
	StartedAt             time.Time         `json:"startedAt"`
	UpdatedAt             time.Time         `json:"updatedAt"`
	EndedAt               *time.Time        `json:"endedAt,omitempty"`
	PositionTicks         int64             `json:"positionTicks"`
	PositionReported      bool              `json:"positionReported,omitempty"`
	RuntimeTicks          int64             `json:"runtimeTicks"`
	DurationSeconds       int64             `json:"durationSeconds"`
	TrafficEstimateMB     float64           `json:"trafficEstimateMB,omitempty"`
	TrafficEstimateSource string            `json:"trafficEstimateSource,omitempty"`
	TrafficPlayedTicks    *int64            `json:"trafficPlayedTicks,omitempty"`
	TrafficStatus         string            `json:"trafficStatus,omitempty"`
	State                 string            `json:"state"`
}

type storedViewing struct {
	Row     viewingRow `json:"row"`
	Session sessionKey `json:"session"`
	seen    bool
}

type titleInfo struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	SeriesID      string `json:"seriesId,omitempty"`
	SeriesName    string `json:"seriesName,omitempty"`
	SeasonNumber  *int   `json:"seasonNumber,omitempty"`
	EpisodeNumber *int   `json:"episodeNumber,omitempty"`
	RuntimeTicks  int64  `json:"runtimeTicks,omitempty"`
}

func usableItem(item *sdk.Item) bool {
	return item != nil && (strings.TrimSpace(item.Name) != "" || item.ID != "" && item.Type != "")
}

func (m titleInfo) complete(row *viewingRow) {
	if m.Name != "" {
		row.Title = m.Name
	}
	if m.Type != "" {
		row.Kind = m.Type
	}
	row.SeriesID, row.SeriesName = m.SeriesID, m.SeriesName
	row.SeasonNumber, row.EpisodeNumber = m.SeasonNumber, m.EpisodeNumber
	if row.RuntimeTicks == 0 && m.RuntimeTicks > 0 {
		row.RuntimeTicks = m.RuntimeTicks
	}
}

type journalFile struct {
	Schema  int                  `json:"schema"`
	Next    int64                `json:"next"`
	Rows    []storedViewing      `json:"rows"`
	Catalog map[string]titleInfo `json:"catalog"`
}

type journal struct {
	mu      sync.RWMutex
	path    string
	rows    map[string]storedViewing
	last    map[sessionKey]string
	live    map[string]struct{}
	catalog map[string]titleInfo
	next    int64
	dirty   uint64
	saved   uint64
	closed  bool
}

func openJournal(dir string) (*journal, error) {
	if dir == "" {
		return nil, errors.New("宿主未提供观影簿数据目录")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	store := &journal{
		path: filepath.Join(dir, "viewings.json"),
		rows: make(map[string]storedViewing), last: make(map[sessionKey]string), live: make(map[string]struct{}),
		catalog: make(map[string]titleInfo),
	}
	file, err := os.Open(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var disk journalFile
	if err := json.NewDecoder(file).Decode(&disk); err != nil {
		return nil, fmt.Errorf("无法读取观影簿存档: %w", err)
	}
	if disk.Schema != 1 || disk.Next < 0 {
		return nil, errors.New("观影簿存档版本不受支持")
	}
	store.next = disk.Next
	if disk.Catalog != nil {
		store.catalog = disk.Catalog
	}
	for _, entry := range disk.Rows {
		row := entry.Row
		sequence, err := strconv.ParseInt(row.ID, 10, 64)
		if err != nil || sequence <= 0 || sequence > store.next || row.ID == "" || row.ItemID == "" || row.UserID == "" {
			return nil, errors.New("观影簿存档包含无效记录")
		}
		if _, duplicate := store.rows[row.ID]; duplicate {
			return nil, errors.New("观影簿存档包含重复记录")
		}
		if row.TrafficStatus == "pending" {
			entry.Row.TrafficStatus = "interrupted"
			store.dirty++
		}
		if entry.Row.estimateTrafficFromBitrate() {
			store.dirty++
		}
		store.rows[row.ID] = entry
		latest := store.rows[store.last[entry.Session]].Row
		if latest.ID == "" || row.StartedAt.After(latest.StartedAt) || row.StartedAt.Equal(latest.StartedAt) && newerID(row.ID, latest.ID) {
			store.last[entry.Session] = row.ID
		}
	}
	return store, nil
}

func newerID(a, b string) bool {
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a > b
}

// apply records only start and stop when no matching session exists. A stop
// without a start remains a useful record with zero confirmed session time.
// An empty result means that the event was ignored.
func (store *journal) apply(eventName string, event playbackEvent) viewingRow {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.closed {
		return viewingRow{}
	}
	key := event.key()
	prior, exists := store.rows[store.last[key]]
	at := event.at
	if exists && at.Before(prior.Row.UpdatedAt) {
		return viewingRow{}
	}
	row := prior.Row
	switch eventName {
	case "playback.started":
		if exists && (at.Equal(row.UpdatedAt) || row.EndedAt == nil && key.Session != "" && at.Sub(row.UpdatedAt) <= staleAfter) {
			return viewingRow{}
		}
		delete(store.live, row.ID)
		row = store.newRow(key, at)
	case "playback.stopped":
		if exists && row.EndedAt != nil && (key.Session != "" || at.Equal(row.UpdatedAt)) {
			return viewingRow{}
		}
		if !exists || row.EndedAt != nil {
			row = store.newRow(key, at)
		}
	default:
		if !exists || row.EndedAt != nil {
			return viewingRow{}
		}
	}
	played := int64(0)
	if row.ID == prior.Row.ID && row.ID != "" {
		if row.TrafficPlayedTicks != nil {
			played = *row.TrafficPlayedTicks
		}
		if prior.seen && row.State == "playing" && !(eventName == "playback.stopped" && event.TimedOut) {
			played += int64(at.Sub(row.UpdatedAt) / (100 * time.Nanosecond))
		}
	}
	row.TrafficPlayedTicks = &played
	row.UpdatedAt = at
	row.DurationSeconds = int64(at.Sub(row.StartedAt) / time.Second)
	if event.ItemName != "" {
		row.Title = event.ItemName
	}
	if event.ItemType != "" {
		row.Kind = event.ItemType
	}
	session := event.Session
	if session.UserName != "" {
		row.UserName = session.UserName
	}
	if session.DeviceName != "" {
		row.Device = session.DeviceName
	}
	if session.Client != "" {
		row.Client = session.Client
	}
	if session.PositionTicks != nil && *session.PositionTicks >= 0 {
		row.PositionTicks = *session.PositionTicks
		row.PositionReported = true
	}
	if session.RuntimeTicks > 0 {
		row.RuntimeTicks = session.RuntimeTicks
	}
	if session.IsPaused != nil {
		row.State = "playing"
		if *session.IsPaused {
			row.State = "paused"
		}
	}
	if eventName == "playback.stopped" {
		ended := at
		row.State = "stopped"
		if event.TimedOut {
			row.State = "stale"
			if exists && prior.Row.EndedAt == nil {
				ended = prior.Row.UpdatedAt
				row.DurationSeconds = int64(ended.Sub(row.StartedAt) / time.Second)
			}
		}
		if event.PlayedToCompletion {
			row.State = "completed"
		}
		row.EndedAt = &ended
	}
	if info, ok := store.catalog[row.ItemID]; ok {
		info.complete(&row)
	}
	store.rows[row.ID] = storedViewing{Row: row, Session: key, seen: true}
	store.last[key] = row.ID
	if row.EndedAt == nil {
		store.live[row.ID] = struct{}{}
	} else {
		delete(store.live, row.ID)
	}
	store.dirty++
	return row
}

func (store *journal) saveTrafficEstimates(amounts map[string]float64, source string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.closed || len(amounts) == 0 {
		return
	}
	for id, amount := range amounts {
		entry, ok := store.rows[id]
		if !ok || entry.Row.EndedAt == nil || (entry.Row.TrafficEstimateMB != 0 &&
			(entry.Row.TrafficEstimateSource != "bitrate" || entry.Row.TrafficStatus != "pending")) {
			return
		}
		if !(amount > 0) || math.IsInf(amount, 0) {
			return
		}
	}
	for id, amount := range amounts {
		entry := store.rows[id]
		entry.Row.TrafficEstimateMB = amount
		entry.Row.TrafficEstimateSource = source
		entry.Row.TrafficStatus = ""
		store.rows[id] = entry
	}
	store.dirty++
}

func (store *journal) setTrafficStatus(id, status string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	entry, ok := store.rows[id]
	if store.closed || !ok || entry.Row.EndedAt == nil ||
		(entry.Row.TrafficEstimateMB > 0 && entry.Row.TrafficStatus != "pending") {
		return
	}
	if entry.Row.TrafficStatus == status {
		return
	}
	entry.Row.estimateTrafficFromBitrate()
	entry.Row.TrafficStatus = status
	if status != "pending" && entry.Row.TrafficEstimateMB > 0 {
		entry.Row.TrafficStatus = ""
	}
	store.rows[id] = entry
	store.dirty++
}

func (row viewingRow) trafficPlayedSeconds() float64 {
	if row.TrafficPlayedTicks != nil {
		return float64(*row.TrafficPlayedTicks) / 1e7
	}
	return float64(row.DurationSeconds)
}

func (row viewingRow) trafficBitrate() float64 {
	if row.NextEmby != nil && row.NextEmby.BitrateMbps > 0 && row.NextEmby.BitrateMbps <= 1e6 {
		return row.NextEmby.BitrateMbps
	}
	return 0
}

func (row *viewingRow) estimateTrafficFromBitrate() bool {
	if row.EndedAt == nil || row.TrafficEstimateMB != 0 {
		return false
	}
	seconds, bitrate := row.trafficPlayedSeconds(), row.trafficBitrate()
	if seconds <= 0 || bitrate == 0 {
		return false
	}
	row.TrafficEstimateMB = bitrate * seconds * 1e6 / (8 * 1024 * 1024)
	row.TrafficEstimateSource = "bitrate"
	row.TrafficStatus = ""
	return true
}

func (store *journal) newRow(key sessionKey, at time.Time) viewingRow {
	store.next++
	return viewingRow{
		ID: strconv.FormatInt(store.next, 10), ItemID: key.Item, UserID: key.User,
		StartedAt: at, State: "playing",
	}
}

func (store *journal) hasTitle(id string) bool {
	store.mu.RLock()
	defer store.mu.RUnlock()
	_, ok := store.catalog[id]
	return ok
}

func (store *journal) addTitle(id string, item *sdk.Item) {
	if !usableItem(item) {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.closed {
		return
	}
	info := titleInfo{
		Name: item.Name, Type: item.Type, SeriesID: item.SeriesID, SeriesName: item.SeriesName,
		SeasonNumber: item.SeasonNumber, EpisodeNumber: item.EpisodeNumber, RuntimeTicks: item.RuntimeTicks,
	}
	found := false
	for key, entry := range store.rows {
		if entry.Row.ItemID == id {
			info.complete(&entry.Row)
			store.rows[key] = entry
			found = true
		}
	}
	if found {
		store.catalog[id] = info
		store.dirty++
	}
}

const staleAfter = 5 * time.Minute

func (store *journal) rowsAt(now time.Time) []viewingRow {
	store.mu.RLock()
	rows := make([]viewingRow, 0, len(store.rows))
	for _, entry := range store.rows {
		row := entry.Row
		if row.EndedAt == nil && (!entry.seen || now.Sub(row.UpdatedAt) > staleAfter) {
			row.State = "stale"
		}
		rows = append(rows, row)
	}
	store.mu.RUnlock()
	sortViewingRows(rows)
	return rows
}

func (store *journal) liveEntries(now time.Time) []storedViewing {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.closed {
		return nil
	}
	entries := make([]storedViewing, 0, len(store.live))
	for id := range store.live {
		entry := store.rows[id]
		if now.Sub(entry.Row.UpdatedAt) > staleAfter {
			delete(store.live, id)
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

func sortViewingRows(rows []viewingRow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].StartedAt.Equal(rows[j].StartedAt) {
			return newerID(rows[i].ID, rows[j].ID)
		}
		return rows[i].StartedAt.After(rows[j].StartedAt)
	})
}

func (store *journal) activePlaybacks(now time.Time) []nextEmbyTarget {
	entries := store.liveEntries(now)
	targets := make([]nextEmbyTarget, 0, len(entries))
	for _, entry := range entries {
		row := entry.Row
		targets = append(targets, nextEmbyTarget{
			id: row.ID, session: entry.Session.Session, item: row.ItemID, userID: row.UserID,
			userName: row.UserName, device: row.Device, client: row.Client,
		})
	}
	return targets
}

func (store *journal) captureNextEmby(id string, observation nextEmbyObservation, at time.Time) {
	store.mu.Lock()
	defer store.mu.Unlock()
	entry, exists := store.rows[id]
	if store.closed || !exists || !entry.seen || entry.Row.EndedAt != nil ||
		at.Sub(entry.Row.UpdatedAt) > staleAfter || store.last[entry.Session] != id {
		return
	}
	row := entry.Row
	if row.PlaybackCity == "" {
		row.PlaybackCity = observation.city
	}
	var prior nextEmbyPlayback
	if row.NextEmby != nil {
		prior = *row.NextEmby
	}
	changed := prior
	sample := observation.playback
	if sample.BitrateMbps > 0 {
		changed.BitrateMbps = sample.BitrateMbps
	}
	if sample.LimitMbps > 0 {
		changed.LimitMbps = sample.LimitMbps
	}
	if sample.Speed != "" {
		changed.Speed = sample.Speed
	}
	if sample.Source != "" {
		changed.Source = sample.Source
	}
	if sample.Mode != "" {
		changed.Mode = sample.Mode
	}
	if sample.AppVersion != "" {
		changed.AppVersion = sample.AppVersion
	}
	if changed != prior {
		row.NextEmby = &changed
	}
	if row == entry.Row {
		return
	}
	entry.Row = row
	store.rows[id] = entry
	store.dirty++
}

func (store *journal) seal() {
	store.mu.Lock()
	store.closed = true
	store.mu.Unlock()
}

func (store *journal) save() error {
	store.mu.RLock()
	sequence := store.dirty
	if sequence == store.saved {
		store.mu.RUnlock()
		return nil
	}
	disk := journalFile{
		Schema: 1, Next: store.next, Rows: make([]storedViewing, 0, len(store.rows)),
		Catalog: make(map[string]titleInfo, len(store.catalog)),
	}
	for _, row := range store.rows {
		disk.Rows = append(disk.Rows, row)
	}
	for id, title := range store.catalog {
		disk.Catalog[id] = title
	}
	store.mu.RUnlock()
	file, err := os.CreateTemp(filepath.Dir(store.path), ".viewings-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(disk)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if err := os.Rename(file.Name(), store.path); err != nil {
		return err
	}
	store.mu.Lock()
	store.saved = sequence
	store.mu.Unlock()
	return nil
}
