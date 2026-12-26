package sdk

import (
	"context"
	"testing"
)

func TestHostDynamicSDKMethods(t *testing.T) {
	done := make(chan error, 1)
	h := startPlugin(t, &Plugin{
		OnInit: func(host *Host) error {
			go func() {
				ctx := context.Background()
				if _, err := host.MatchExternalItems(ctx, []ExternalMatchQuery{{Key: "k1", TMDB: "100"}}); err != nil {
					done <- err
					return
				}
				if _, err := host.ListMediaCatalog(ctx, CatalogListRequest{Limit: 10, IncludeMediaInfo: true}); err != nil {
					done <- err
					return
				}
				if _, err := host.UpsertDynamicLibrary(ctx, DynamicLibraryUpsertRequest{ExternalID: "top", Name: "Top", Type: "movies"}); err != nil {
					done <- err
					return
				}
				if _, err := host.ReplaceDynamicMembers(ctx, DynamicMembersReplaceRequest{ExternalID: "top", Members: []DynamicLibraryMember{{ItemID: "1", Position: 1}}}); err != nil {
					done <- err
					return
				}
				if _, err := host.GetDynamicLibrary(ctx, DynamicLibraryGetRequest{ExternalID: "top", IncludeMembers: true}); err != nil {
					done <- err
					return
				}
				if _, err := host.ListDynamicLibraries(ctx); err != nil {
					done <- err
					return
				}
				if err := host.DeleteDynamicLibrary(ctx, "top"); err != nil {
					done <- err
					return
				}
				done <- nil
			}()
			return nil
		},
	})

	h.send(map[string]any{
		"id": 1, "method": "initialize",
		"params": map[string]any{"protocol": ProtocolVersion, "plugin": map[string]any{"id": "demo", "version": "0.1.0", "dataDir": t.TempDir()}},
	})
	_ = h.next() // initialize response

	expected := []struct {
		method string
		result any
	}{
		{"host.items.matchExternal", map[string]any{"results": []any{map[string]any{"key": "k1", "status": "matched", "itemId": "1"}}}},
		{"host.items.list", map[string]any{"items": []any{map[string]any{"id": "1", "name": "Demo"}}, "nextCursor": 0, "hasMore": false}},
		{"host.dynamic.upsert", map[string]any{"libraryId": "9", "externalId": "top", "name": "Top", "type": "movies", "kind": "chart", "created": true}},
		{"host.dynamic.replaceMembers", map[string]any{"libraryId": "9", "externalId": "top", "revision": 1, "memberCount": 1}},
		{"host.dynamic.get", map[string]any{"libraryId": "9", "externalId": "top", "revision": 1, "memberCount": 1, "members": []any{map[string]any{"itemId": "1", "position": 1}}}},
		{"host.dynamic.list", map[string]any{"items": []any{map[string]any{"libraryId": "9", "externalId": "top"}}}},
		{"host.dynamic.delete", map[string]any{"deleted": true}},
	}
	for _, exp := range expected {
		msg := h.next()
		if msg["method"] != exp.method {
			t.Fatalf("预期 RPC 方法 %s，实际 %v", exp.method, msg["method"])
		}
		h.send(map[string]any{"id": msg["id"], "result": exp.result})
	}
	if err := <-done; err != nil {
		t.Fatalf("SDK 调用失败: %v", err)
	}
}
