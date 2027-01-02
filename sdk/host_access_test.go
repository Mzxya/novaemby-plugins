package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
)

func TestHostAccessRPCWrappers(t *testing.T) {
	pr, pw := io.Pipe()
	c := newConn(pw)
	h := &Host{conn: c}

	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			var req message
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				continue
			}
			var res any
			switch req.Method {
			case "host.users.list":
				res = UserListResponse{Total: 1, Items: []HostUser{{ID: "u1", EmbyID: "e1", Name: "Alice", HasAvatar: true}}}
			case "host.sessions":
				res = map[string]any{"items": []HostSession{{ID: "s1", UserName: "Alice", Client: "Infuse"}}}
			case "host.items.browse":
				res = BrowseItemsResponse{Total: 1, Items: []BrowseItem{{ID: "1", Type: "CollectionFolder", Name: "电影", IsFolder: true}}}
			case "host.item.image":
				var imgReq ItemImageRequest
				_ = json.Unmarshal(req.Params, &imgReq)
				if imgReq.ItemID == "404" {
					c.deliver(message{ID: req.ID, Error: &RPCError{Code: 404, Message: "not found"}})
					continue
				}
				res = ItemImageResponse{ContentType: "image/jpeg", Width: 480, Height: 720, DataBase64: "/9j/4AAQ"}
			case "host.item.userStats":
				res = ItemUserStatsResponse{ItemID: "10", ItemType: "Movie", ItemName: "沙丘", Total: 1, Users: []ItemUserStat{{UserID: "u1", UserName: "Alice", Played: true, PlayCount: 2}}}
			case "host.notify":
				var nReq NotifyRequest
				_ = json.Unmarshal(req.Params, &nReq)
				if nReq.PhotoBase64 != "" && nReq.PhotoFilename == "" {
					c.deliver(message{ID: req.ID, Error: &RPCError{Code: 400, Message: "missing filename"}})
					continue
				}
				res = NotifyResponse{Queued: true, HasSubscriber: true}
			}
			b, _ := json.Marshal(res)
			c.deliver(message{ID: req.ID, Result: b})
		}
	}()

	ctx := context.Background()
	users, err := h.ListUsers(ctx, UserListRequest{Limit: 10})
	if err != nil || users.Total != 1 || users.Items[0].EmbyID != "e1" {
		t.Fatalf("ListUsers 异常: %+v, err=%v", users, err)
	}
	sessions, err := h.ListSessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Client != "Infuse" {
		t.Fatalf("ListSessions 异常: %+v, err=%v", sessions, err)
	}
	browse, err := h.BrowseItems(ctx, BrowseItemsRequest{Mode: "libraries"})
	if err != nil || browse.Total != 1 || browse.Items[0].Name != "电影" {
		t.Fatalf("BrowseItems 异常: %+v, err=%v", browse, err)
	}
	img, err := h.ItemImage(ctx, ItemImageRequest{ItemID: "10", Type: "Primary", MaxWidth: 600})
	if err != nil || img.ContentType != "image/jpeg" || img.Width != 480 || img.DataBase64 != "/9j/4AAQ" {
		t.Fatalf("ItemImage 异常: %+v, err=%v", img, err)
	}
	if _, err := h.ItemImage(ctx, ItemImageRequest{ItemID: "404"}); err != ErrNotFound {
		t.Fatalf("ItemImage 404 应映射为 ErrNotFound，实际: %v", err)
	}
	stats, err := h.ItemUserStats(ctx, ItemUserStatsRequest{ItemID: "10"})
	if err != nil || stats.ItemName != "沙丘" || len(stats.Users) != 1 || !stats.Users[0].Played {
		t.Fatalf("ItemUserStats 异常: %+v, err=%v", stats, err)
	}
	nres, err := h.Notify(ctx, NotifyRequest{Title: "日报", Body: "测试", PhotoBase64: "/9j/4AAQ", PhotoFilename: "poster.jpg"})
	if err != nil || !nres.Queued || !nres.HasSubscriber {
		t.Fatalf("Notify 异常: %+v, err=%v", nres, err)
	}
	_ = pw.Close()
	<-done
}
