package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

// userCache 缓存宿主用户目录（TTL 60 秒，收到 user.* 事件立即失效），支持按内部 ID、Emby ID 及大小写/连字符 UUID 互查。
type userCache struct {
	mu       sync.RWMutex
	loadedAt time.Time
	list     []sdk.HostUser
	byID     map[string]sdk.HostUser
	byEmby   map[string]sdk.HostUser
	ttl      time.Duration
}

func newUserCache() *userCache {
	return &userCache{
		byID:   map[string]sdk.HostUser{},
		byEmby: map[string]sdk.HostUser{},
		ttl:    60 * time.Second,
	}
}

func normalizeUUIDKey(raw string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
}

func (c *userCache) invalidate() {
	c.mu.Lock()
	c.loadedAt = time.Time{}
	c.mu.Unlock()
}

func (c *userCache) ensure(ctx context.Context, h *sdk.Host) ([]sdk.HostUser, error) {
	c.mu.RLock()
	if !c.loadedAt.IsZero() && time.Since(c.loadedAt) < c.ttl {
		out := append([]sdk.HostUser(nil), c.list...)
		c.mu.RUnlock()
		return out, nil
	}
	c.mu.RUnlock()

	if h == nil {
		return nil, nil
	}
	all := make([]sdk.HostUser, 0, 64)
	offset := 0
	const pageSize = 500
	for {
		res, err := h.ListUsers(ctx, sdk.UserListRequest{Offset: offset, Limit: pageSize})
		if err != nil {
			// 拉取失败时若有旧缓存则优雅降级返回旧缓存
			c.mu.RLock()
			cached := append([]sdk.HostUser(nil), c.list...)
			hasOld := !c.loadedAt.IsZero()
			c.mu.RUnlock()
			if hasOld {
				return cached, nil
			}
			return nil, err
		}
		all = append(all, res.Items...)
		if len(res.Items) < pageSize || int64(len(all)) >= res.Total {
			break
		}
		offset += len(res.Items)
	}

	byID := make(map[string]sdk.HostUser, len(all))
	byEmby := make(map[string]sdk.HostUser, len(all))
	for _, u := range all {
		idKey := normalizeUUIDKey(u.ID)
		embyKey := normalizeUUIDKey(u.EmbyID)
		if embyKey == "" {
			embyKey = idKey
		}
		if idKey != "" {
			byID[idKey] = u
		}
		if embyKey != "" {
			byEmby[embyKey] = u
		}
	}

	c.mu.Lock()
	c.list = all
	c.byID = byID
	c.byEmby = byEmby
	c.loadedAt = time.Now()
	c.mu.Unlock()
	return append([]sdk.HostUser(nil), all...), nil
}

func (c *userCache) lookup(ctx context.Context, h *sdk.Host, rawID string) (sdk.HostUser, bool) {
	key := normalizeUUIDKey(rawID)
	if key == "" {
		return sdk.HostUser{}, false
	}
	_, _ = c.ensure(ctx, h)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if u, ok := c.byEmby[key]; ok {
		return u, true
	}
	if u, ok := c.byID[key]; ok {
		return u, true
	}
	return sdk.HostUser{}, false
}

// canonicalUserID 将内部 ID 或任意格式 UUID 规范化为 Emby 32 位小写十六进制公开 ID。
func (c *userCache) canonicalUserID(ctx context.Context, h *sdk.Host, rawID string) string {
	key := normalizeUUIDKey(rawID)
	if key == "" {
		return ""
	}
	if u, ok := c.lookup(ctx, h, key); ok {
		if ek := normalizeUUIDKey(u.EmbyID); ek != "" {
			return ek
		}
		return normalizeUUIDKey(u.ID)
	}
	return key
}

// matchUserIDs 返回与输入 ID 对应的全部可能形式（EmbyID + 内部 ID），用于兼容旧数据查询。
func (c *userCache) matchUserIDs(ctx context.Context, h *sdk.Host, rawID string) []string {
	key := normalizeUUIDKey(rawID)
	if key == "" {
		return nil
	}
	seen := map[string]bool{key: true}
	out := []string{key}
	if trimmed := strings.TrimSpace(rawID); trimmed != "" && !seen[trimmed] {
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	if u, ok := c.lookup(ctx, h, key); ok {
		for _, cand := range []string{normalizeUUIDKey(u.EmbyID), normalizeUUIDKey(u.ID), u.EmbyID, u.ID} {
			if cand != "" && !seen[cand] {
				seen[cand] = true
				out = append(out, cand)
			}
		}
	}
	return out
}
