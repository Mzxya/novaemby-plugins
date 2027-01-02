package sdk

import (
	"context"
	"encoding/json"
	"errors"
)

// ───── 宿主只读查询与通知能力（manifest 的 permissions，需要 NovaEmby 0.18.19+）─────

const (
	PermUsersRead    = "users.read"
	PermSessionsRead = "sessions.read"
	PermItemsBrowse  = "items.browse"
	PermUserDataRead = "userdata.read"
	PermNotify       = "notify"
)

// UserListRequest 分页查询用户请求（host.users.list）。
type UserListRequest struct {
	Search string `json:"search,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// HostUser 宿主返回的只读用户信息（不含密码哈希）。
type HostUser struct {
	ID             string `json:"id"`
	EmbyID         string `json:"embyId"`
	Name           string `json:"name"`
	HasAvatar      bool   `json:"hasAvatar"`
	IsAdmin        bool   `json:"isAdmin"`
	IsDisabled     bool   `json:"isDisabled"`
	LastLoginAt    int64  `json:"lastLoginAt,omitempty"`
	LastActivityAt int64  `json:"lastActivityAt,omitempty"`
}

// UserListResponse 分页用户列表响应。
type UserListResponse struct {
	Items []HostUser `json:"items"`
	Total int64      `json:"total"`
}

// ListUsers 分页查询宿主用户目录（需在 manifest.permissions 中声明 users.read）。
func (h *Host) ListUsers(ctx context.Context, req UserListRequest) (*UserListResponse, error) {
	var out UserListResponse
	if err := h.conn.call(ctx, "host.users.list", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionPlayState 活跃会话的播放状态。
type SessionPlayState struct {
	PositionTicks       *int64 `json:"positionTicks,omitempty"`
	IsPaused            bool   `json:"isPaused"`
	PlayMethod          string `json:"playMethod,omitempty"`
	MediaSourceID       string `json:"mediaSourceId,omitempty"`
	PlaySessionID       string `json:"playSessionId,omitempty"`
	AudioStreamIndex    *int   `json:"audioStreamIndex,omitempty"`
	SubtitleStreamIndex *int   `json:"subtitleStreamIndex,omitempty"`
}

// SessionItem 正在播放的条目摘要（MediaStreams 已脱敏不含真实路径）。
type SessionItem struct {
	ID              string            `json:"id"`
	Type            string            `json:"type"`
	Name            string            `json:"name"`
	OriginalTitle   string            `json:"originalTitle,omitempty"`
	Year            int               `json:"year,omitempty"`
	RuntimeTicks    int64             `json:"runtimeTicks,omitempty"`
	SeriesID        string            `json:"seriesId,omitempty"`
	SeriesName      string            `json:"seriesName,omitempty"`
	SeasonID        string            `json:"seasonId,omitempty"`
	ParentID        string            `json:"parentId,omitempty"`
	SeasonNumber    *int              `json:"seasonNumber,omitempty"`
	EpisodeNumber   *int              `json:"episodeNumber,omitempty"`
	Bitrate         int64             `json:"bitrate,omitempty"`
	Container       string            `json:"container,omitempty"`
	PrimaryImageTag string            `json:"primaryImageTag,omitempty"`
	MediaStreams    []json.RawMessage `json:"mediaStreams,omitempty"`
}

// HostSession 活跃/正在播放会话摘要（host.sessions）。
type HostSession struct {
	ID             string            `json:"id"`
	UserID         string            `json:"userId,omitempty"`
	EmbyUserID     string            `json:"embyUserId,omitempty"`
	UserName       string            `json:"userName,omitempty"`
	HasAvatar      bool              `json:"hasAvatar"`
	Client         string            `json:"client,omitempty"`
	DeviceID       string            `json:"deviceId,omitempty"`
	DeviceName     string            `json:"deviceName,omitempty"`
	AppVersion     string            `json:"appVersion,omitempty"`
	RemoteAddr     string            `json:"remoteAddr,omitempty"`
	LastActivityAt int64             `json:"lastActivityAt,omitempty"`
	PlayState      *SessionPlayState `json:"playState,omitempty"`
	NowPlayingItem *SessionItem      `json:"nowPlayingItem,omitempty"`
}

// ListSessions 查询当前活跃会话与正在播放详情（需在 manifest.permissions 中声明 sessions.read）。
func (h *Host) ListSessions(ctx context.Context) ([]HostSession, error) {
	var out struct {
		Items []HostSession `json:"items"`
	}
	if err := h.conn.call(ctx, "host.sessions", struct{}{}, &out); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return []HostSession{}, nil
	}
	return out.Items, nil
}

// BrowseItemsRequest 条目只读浏览请求（host.items.browse）。
// Mode: "libraries" / "children" / "search" / "ancestors"。
type BrowseItemsRequest struct {
	Mode     string   `json:"mode"`
	ParentID string   `json:"parentId,omitempty"`
	ItemID   string   `json:"itemId,omitempty"`
	Query    string   `json:"query,omitempty"`
	Types    []string `json:"types,omitempty"`
	Offset   int      `json:"offset,omitempty"`
	Limit    int      `json:"limit,omitempty"`
}

// BrowseItem 只读浏览条目（不含物理路径和 .strm 地址）。
type BrowseItem struct {
	ID            string `json:"id"`
	LibraryID     string `json:"libraryId,omitempty"`
	ParentID      string `json:"parentId,omitempty"`
	Type          string `json:"type"`
	Name          string `json:"name"`
	Year          int    `json:"year,omitempty"`
	SeriesID      string `json:"seriesId,omitempty"`
	SeriesName    string `json:"seriesName,omitempty"`
	SeasonID      string `json:"seasonId,omitempty"`
	SeasonName    string `json:"seasonName,omitempty"`
	SeasonNumber  *int   `json:"seasonNumber,omitempty"`
	EpisodeNumber *int   `json:"episodeNumber,omitempty"`
	IsFolder      bool   `json:"isFolder"`
}

// BrowseItemsResponse 只读浏览响应。
type BrowseItemsResponse struct {
	Items []BrowseItem `json:"items"`
	Total int64        `json:"total"`
}

// BrowseItems 只读浏览媒体库树、搜索条目或查询祖先路径（需在 manifest.permissions 中声明 items.browse）。
func (h *Host) BrowseItems(ctx context.Context, req BrowseItemsRequest) (*BrowseItemsResponse, error) {
	var out BrowseItemsResponse
	err := h.conn.call(ctx, "host.items.browse", req, &out)
	var re *RPCError
	if errors.As(err, &re) && re.Code == 404 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ItemImageRequest 只读读取条目纯净图片请求（host.item.image，需要 NovaEmby 0.18.20+）。
type ItemImageRequest struct {
	ItemID   string `json:"itemId"`
	Type     string `json:"type,omitempty"`     // Primary / Backdrop / Thumb / Logo，默认 Primary
	MaxWidth int    `json:"maxWidth,omitempty"` // 120..900，默认 480
}

// ItemImageResponse 只读条目图片响应（缩放后的纯净原图，不含角标与磁盘路径）。
type ItemImageResponse struct {
	ContentType string `json:"contentType"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	DataBase64  string `json:"dataBase64"`
}

// ItemImage 只读读取条目纯净原图的缩放副本（需在 manifest.permissions 中声明 items.browse）。
// 条目或图片不存在时返回 ErrNotFound。
func (h *Host) ItemImage(ctx context.Context, req ItemImageRequest) (*ItemImageResponse, error) {
	var out ItemImageResponse
	err := h.conn.call(ctx, "host.item.image", req, &out)
	var re *RPCError
	if errors.As(err, &re) && re.Code == 404 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ItemUserStatsRequest 按条目分页查询各用户观看状态（host.item.userStats）。
type ItemUserStatsRequest struct {
	ItemID string `json:"itemId"`
	Search string `json:"search,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// ItemUserStat 单个用户对条目的观看状态与子集数汇总。
type ItemUserStat struct {
	UserID        string `json:"userId"`
	EmbyUserID    string `json:"embyUserId"`
	UserName      string `json:"userName"`
	HasAvatar     bool   `json:"hasAvatar"`
	Played        bool   `json:"played"`
	PlayCount     int    `json:"playCount"`
	PositionTicks int64  `json:"positionTicks,omitempty"`
	LastPlayedAt  int64  `json:"lastPlayedAt,omitempty"`
	ChildWatched  int    `json:"childWatched,omitempty"`
	ChildTotal    int    `json:"childTotal,omitempty"`
	HasChildStats bool   `json:"hasChildStats,omitempty"`
}

// ItemUserStatsResponse 按条目查询各用户观看状态响应。
type ItemUserStatsResponse struct {
	ItemID   string         `json:"itemId"`
	ItemType string         `json:"itemType"`
	ItemName string         `json:"itemName"`
	Total    int64          `json:"total"`
	Users    []ItemUserStat `json:"users"`
}

// ItemUserStats 分页读取目标条目在各用户下的已看状态与剧/季汇总（需声明 users.read 与 userdata.read）。
func (h *Host) ItemUserStats(ctx context.Context, req ItemUserStatsRequest) (*ItemUserStatsResponse, error) {
	var out ItemUserStatsResponse
	err := h.conn.call(ctx, "host.item.userStats", req, &out)
	var re *RPCError
	if errors.As(err, &re) && re.Code == 404 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// NotifyRequest 通过宿主通知渠道推送插件通知请求（host.notify）。
type NotifyRequest struct {
	Title         string `json:"title"`
	Body          string `json:"body"`
	Severity      string `json:"severity,omitempty"`      // info / warn / error
	Tag           string `json:"tag,omitempty"`           // 可选分类标签
	PhotoBase64   string `json:"photoBase64,omitempty"`   // 可选附带图片（JPEG/PNG，上限 6 MiB，需要 NovaEmby 0.18.20+）
	PhotoFilename string `json:"photoFilename,omitempty"` // 可选图片文件名
}

// NotifyResponse 推送结果。
type NotifyResponse struct {
	Queued        bool `json:"queued"`
	HasSubscriber bool `json:"hasSubscriber"`
}

// Notify 通过 NovaEmby 的 Telegram 与 Webhook 通知渠道推送插件通知（需声明 notify 权限，每分钟限 10 条）。
func (h *Host) Notify(ctx context.Context, req NotifyRequest) (*NotifyResponse, error) {
	var out NotifyResponse
	if err := h.conn.call(ctx, "host.notify", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
