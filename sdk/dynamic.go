package sdk

import (
	"context"
	"errors"
)

// ───── 插件托管动态媒体库与批量匹配（manifest 的 dynamicLibraries: true）─────

const (
	DynamicKindChart    = "chart"    // 外部榜单库
	DynamicKindCategory = "category" // 属性分类库
)

// ExternalMatchQuery 单条外部编号匹配查询（至少填写 tmdb / imdb / tvdb / douban 之一）。
type ExternalMatchQuery struct {
	Key        string   `json:"key,omitempty"`
	Type       string   `json:"type,omitempty"` // Movie / Series / 空
	LibraryIDs []string `json:"libraryIds,omitempty"`
	TMDB       string   `json:"tmdb,omitempty"`
	IMDb       string   `json:"imdb,omitempty"`
	TVDB       string   `json:"tvdb,omitempty"`
	Douban     string   `json:"douban,omitempty"`
}

// ExternalMatchCandidate 命中的本地媒体条目摘要。
type ExternalMatchCandidate struct {
	ItemID      string            `json:"itemId"`
	LibraryID   string            `json:"libraryId"`
	Type        string            `json:"type"`
	Name        string            `json:"name"`
	Year        int               `json:"year,omitempty"`
	Path        string            `json:"path,omitempty"`
	ProviderIDs map[string]string `json:"providerIds,omitempty"`
}

// ExternalMatchResult 单条外部编号匹配结果：Status 为 matched / unmatched / ambiguous / conflict，绝不静默猜选。
type ExternalMatchResult struct {
	Key        string                   `json:"key,omitempty"`
	Status     string                   `json:"status"`
	ItemID     string                   `json:"itemId,omitempty"`
	Match      *ExternalMatchCandidate  `json:"match,omitempty"`
	Candidates []ExternalMatchCandidate `json:"candidates,omitempty"`
	Conflict   string                   `json:"conflict,omitempty"`
}

// ExternalMatchResponse 批量外部编号匹配响应。
type ExternalMatchResponse struct {
	Results []ExternalMatchResult `json:"results"`
}

// CatalogListRequest 分页列举媒体条目只读摘要（每页最多 200 条）。
type CatalogListRequest struct {
	LibraryIDs       []string `json:"libraryIds,omitempty"`
	Types            []string `json:"types,omitempty"` // Movie / Series / Episode / Video，默认 Movie + Series
	Cursor           int64    `json:"cursor,omitempty"`
	Limit            int      `json:"limit,omitempty"`
	IncludeMediaInfo bool     `json:"includeMediaInfo,omitempty"`
}

// MediaSourceSummary 版本媒体流只读摘要（不含 .strm 目标地址）。
type MediaSourceSummary struct {
	SourceID          string   `json:"sourceId"`
	Path              string   `json:"path"`
	IsStrm            bool     `json:"isStrm"`
	Container         string   `json:"container,omitempty"`
	Size              int64    `json:"size,omitempty"`
	Width             int      `json:"width,omitempty"`
	Height            int      `json:"height,omitempty"`
	VideoCodec        string   `json:"videoCodec,omitempty"`
	VideoRange        string   `json:"videoRange,omitempty"`
	Bitrate           int64    `json:"bitrate,omitempty"`
	AudioCodecs       []string `json:"audioCodecs,omitempty"`
	AudioLanguages    []string `json:"audioLanguages,omitempty"`
	SubtitleLanguages []string `json:"subtitleLanguages,omitempty"`
	SubtitleCodecs    []string `json:"subtitleCodecs,omitempty"`
}

// CatalogItem 条目只读摘要。
type CatalogItem struct {
	ID            string               `json:"id"`
	LibraryID     string               `json:"libraryId"`
	Type          string               `json:"type"`
	Name          string               `json:"name"`
	OriginalTitle string               `json:"originalTitle,omitempty"`
	Year          int                  `json:"year,omitempty"`
	Path          string               `json:"path,omitempty"`
	ProviderIDs   map[string]string    `json:"providerIds,omitempty"`
	Genres        []string             `json:"genres,omitempty"`
	Tags          []string             `json:"tags,omitempty"`
	Countries     []string             `json:"countries,omitempty"`
	MediaSources  []MediaSourceSummary `json:"mediaSources,omitempty"`
}

// CatalogListResponse 分页条目摘要响应。
type CatalogListResponse struct {
	Items      []CatalogItem `json:"items"`
	NextCursor int64         `json:"nextCursor"`
	HasMore    bool          `json:"hasMore"`
}

// DynamicLibraryUpsertRequest 创建或幂等更新托管动态库。
type DynamicLibraryUpsertRequest struct {
	ExternalID  string `json:"externalId"`
	Name        string `json:"name"`
	Type        string `json:"type"`                  // movies / tvshows / mixed
	Kind        string `json:"kind,omitempty"`        // chart / category（默认 chart）
	Description string `json:"description,omitempty"` // 最多 500 字符
}

// DynamicLibraryMember 展示库中的单个成员与排序位置。
type DynamicLibraryMember struct {
	ItemID   string `json:"itemId"`
	Position int    `json:"position"`
}

// DynamicMembersReplaceRequest 全量原子替换展示库成员（单次最多 10000 条）。
type DynamicMembersReplaceRequest struct {
	ExternalID       string                 `json:"externalId"`
	ExpectedRevision *int64                 `json:"expectedRevision,omitempty"`
	DedupeByTitle    bool                   `json:"dedupeByTitle,omitempty"`
	Message          string                 `json:"message,omitempty"`
	Members          []DynamicLibraryMember `json:"members"`
}

// DynamicMembersReplaceResult 全量替换成员的返回结果。
type DynamicMembersReplaceResult struct {
	LibraryID    string `json:"libraryId"`
	ExternalID   string `json:"externalId"`
	Revision     int64  `json:"revision"`
	MemberCount  int    `json:"memberCount"`
	Added        int    `json:"added"`
	Removed      int    `json:"removed"`
	Deduplicated int    `json:"deduplicated"`
	UpdatedAt    int64  `json:"updatedAt"`
}

// DynamicLibraryGetRequest 读回单个托管动态库及其成员。
type DynamicLibraryGetRequest struct {
	ExternalID     string `json:"externalId"`
	IncludeMembers bool   `json:"includeMembers,omitempty"`
	Offset         int    `json:"offset,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// DynamicLibrary 托管动态媒体库状态与成员视图。
type DynamicLibrary struct {
	LibraryID   string                 `json:"libraryId"`
	PluginID    string                 `json:"pluginId"`
	PluginName  string                 `json:"pluginName,omitempty"`
	ExternalID  string                 `json:"externalId"`
	Name        string                 `json:"name"`
	Type        string                 `json:"type"`
	Kind        string                 `json:"kind"`
	Description string                 `json:"description,omitempty"`
	Revision    int64                  `json:"revision"`
	MemberCount int                    `json:"memberCount"`
	LastSuccess int64                  `json:"lastSuccess"`
	Added       int                    `json:"added"`
	Removed     int                    `json:"removed"`
	Message     string                 `json:"message,omitempty"`
	CreatedAt   int64                  `json:"createdAt"`
	UpdatedAt   int64                  `json:"updatedAt"`
	Created     bool                   `json:"created,omitempty"`
	Members     []DynamicLibraryMember `json:"members,omitempty"`
}

// MatchExternalItems 按外部编号批量匹配已有媒体（单批最多 500 条）。
func (h *Host) MatchExternalItems(ctx context.Context, queries []ExternalMatchQuery) (*ExternalMatchResponse, error) {
	var out ExternalMatchResponse
	err := h.conn.call(ctx, "host.items.matchExternal", map[string]any{"queries": queries}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListMediaCatalog 分页只读列举正常媒体库中的条目与 MediaInfo 摘要（每页最多 200 条）。
func (h *Host) ListMediaCatalog(ctx context.Context, req CatalogListRequest) (*CatalogListResponse, error) {
	var out CatalogListResponse
	err := h.conn.call(ctx, "host.items.list", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpsertDynamicLibrary 按稳定 externalId 幂等创建或更新本插件的托管动态媒体库（manifest 需声明 dynamicLibraries: true）。
func (h *Host) UpsertDynamicLibrary(ctx context.Context, req DynamicLibraryUpsertRequest) (*DynamicLibrary, error) {
	var out DynamicLibrary
	err := h.conn.call(ctx, "host.dynamic.upsert", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ReplaceDynamicMembers 全量原子替换本插件托管动态库成员（去重、失败回滚保留上一版）。
func (h *Host) ReplaceDynamicMembers(ctx context.Context, req DynamicMembersReplaceRequest) (*DynamicMembersReplaceResult, error) {
	var out DynamicMembersReplaceResult
	err := h.conn.call(ctx, "host.dynamic.replaceMembers", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetDynamicLibrary 读回本插件某个托管动态库的状态、revision 及可选有序成员列表。不存在返回 ErrNotFound。
func (h *Host) GetDynamicLibrary(ctx context.Context, req DynamicLibraryGetRequest) (*DynamicLibrary, error) {
	var out DynamicLibrary
	err := h.conn.call(ctx, "host.dynamic.get", req, &out)
	var re *RPCError
	if errors.As(err, &re) && re.Code == 404 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListDynamicLibraries 列出本插件名下的全部托管动态库。
func (h *Host) ListDynamicLibraries(ctx context.Context) ([]DynamicLibrary, error) {
	var out struct {
		Items []DynamicLibrary `json:"items"`
	}
	if err := h.conn.call(ctx, "host.dynamic.list", struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// DeleteDynamicLibrary 删除本插件某个托管动态库（只删展示关系，绝不删原媒体/STRM/NFO）。不存在返回 ErrNotFound。
func (h *Host) DeleteDynamicLibrary(ctx context.Context, externalID string) error {
	err := h.conn.call(ctx, "host.dynamic.delete", map[string]string{"externalId": externalID}, nil)
	var re *RPCError
	if errors.As(err, &re) && re.Code == 404 {
		return ErrNotFound
	}
	return err
}
