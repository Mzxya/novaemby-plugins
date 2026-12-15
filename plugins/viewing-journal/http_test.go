package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

func TestLocalDatesSearchAndItemFilter(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 1, 0, 0, 0, zone)
	rows := []viewingRow{
		{ItemID: "3", Title: "第一集", SeriesName: "新剧", UserID: "one", Kind: "Episode", State: "completed", StartedAt: now.Add(-30 * time.Minute), DurationSeconds: 25},
		{ItemID: "2", Title: "昨日电影", UserID: "one", Kind: "Movie", State: "stopped", StartedAt: now.Add(-2 * time.Hour), DurationSeconds: 12},
		{ItemID: "3", Title: "第一集", UserID: "two", Kind: "Episode", State: "stopped", StartedAt: now.Add(-2 * time.Hour), DurationSeconds: 14},
	}
	totals, daily, recent := summarize(rows, now, zone, 7, "one")
	if totals != (periodTotals{Plays: 2, TotalSeconds: 37, Titles: 2, Finished: 1}) || len(recent) != 2 ||
		daily[5] != (daySummary{Date: "2026-12-01", Seconds: 12, Plays: 1}) ||
		daily[6] != (daySummary{Date: "2026-12-02", Seconds: 25, Plays: 1}) {
		t.Fatalf("incorrect summary or timezone boundaries: %#v %#v", totals, daily)
	}
	filter, err := readFilter(url.Values{
		"user": {"one"}, "kind": {"episode"}, "q": {"新剧"}, "status": {"completed"},
		"item": {"3"}, "from": {"2026-12-02"}, "to": {"2026-12-02"},
	}, zone)
	if err != nil || !filter.matches(rows[0]) || filter.matches(rows[1]) || filter.matches(rows[2]) {
		t.Fatalf("filters were not combined: %#v %v", filter, err)
	}
}

func TestDailyTrafficUsesPlaybackDateAndSelectedUser(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 12, 3, 2, 0, 0, 0, zone)
	previousDay := now.Add(-3 * time.Hour)
	rows := []viewingRow{
		{UserID: "one", StartedAt: now, TrafficEstimateMB: 192},
		{UserID: "one", StartedAt: now, TrafficEstimateMB: 128},
		{UserID: "one", StartedAt: now},
		{UserID: "two", StartedAt: now, TrafficEstimateMB: 512},
		{UserID: "one", StartedAt: previousDay, EndedAt: &now, TrafficEstimateMB: 64},
		{UserID: "one", StartedAt: now.AddDate(0, 0, -7), TrafficEstimateMB: 4096},
	}
	_, filtered, _ := summarize(rows, now, zone, 7, "one")
	last := filtered[6]
	if last.Plays != 3 || last.TrafficPlays != 2 || last.TrafficEstimateMB != 320 {
		t.Fatalf("incorrect user traffic or coverage: %+v", last)
	}
	if day := filtered[5]; day.TrafficPlays != 1 || day.TrafficEstimateMB != 64 {
		t.Fatalf("overnight play must use its start date: %+v", day)
	}
	if day := filtered[4]; day.TrafficPlays != 0 || day.TrafficEstimateMB != 0 {
		t.Fatalf("missing day should have no estimate: %+v", day)
	}
	_, all, _ := summarize(rows, now, zone, 7, "")
	if day := all[6]; day.TrafficPlays != 3 || day.TrafficEstimateMB != 832 {
		t.Fatalf("incorrect totals across accounts: %+v", day)
	}
}

func TestActiveListsConcurrentSessionsIndependentlyOfHistory(t *testing.T) {
	store, err := openJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, session := range []struct {
		user, id, device, state string
		when                    time.Time
	}{
		{"one", "tv", "TV", "playing", now.Add(-time.Minute)},
		{"one", "phone", "Phone", "paused", now.Add(-40 * time.Second)},
		{"two", "tablet", "Tablet", "playing", now.Add(-20 * time.Second)},
		{"two", "finished", "TV", "stopped", now.Add(-2 * time.Minute)},
		{"two", "offline", "Phone", "playing", now.Add(-staleAfter - time.Minute)},
	} {
		item := playbackEvent{Session: playbackSession{
			UserID: identifier(session.user), ItemID: "same-movie", PlaySessionID: identifier(session.id), DeviceName: session.device,
		}, at: session.when}
		store.apply("playback.started", item)
		item.at = item.at.Add(time.Second)
		switch session.state {
		case "paused":
			paused := true
			item.Session.IsPaused = &paused
			store.apply("playback.paused", item)
		case "stopped":
			store.apply("playback.stopped", item)
		}
	}
	app := new(application)
	app.state.Store(&journalRuntime{history: store, zone: time.UTC})
	read := func(query url.Values) []viewingRow {
		t.Helper()
		response := app.active(nil, &sdk.Request{Query: query})
		var result struct{ Rows []viewingRow }
		if err := json.Unmarshal(response.Body, &result); err != nil || response.Status != http.StatusOK {
			t.Fatalf("could not read live sessions: %s", response.Body)
		}
		return result.Rows
	}
	all := read(nil)
	if len(all) != 3 || all[0].Device != "Tablet" || all[1].State != "paused" || all[2].Device != "TV" {
		t.Fatalf("incorrect live sessions: %#v", all)
	}
	filtered := read(url.Values{"user": {"one"}})
	if len(filtered) != 2 || filtered[0].ID == filtered[1].ID {
		t.Fatalf("the same user's devices were not tracked independently: %#v", filtered)
	}
	stats, _, recent := summarize(store.rowsAt(now), now, time.UTC, 7, "")
	if stats.Plays != 5 || len(recent) != 2 || recent[0].State != "stopped" || recent[1].State != "stale" {
		t.Fatalf("live sessions should count in statistics while remaining separate from past activity: %#v %#v", stats, recent)
	}
	store.apply("playback.stopped", playbackEvent{
		Session: playbackSession{UserID: "one", ItemID: "same-movie", PlaySessionID: "phone"},
		at:      now,
	})
	filtered = read(url.Values{"user": {"one"}})
	if len(filtered) != 1 || filtered[0].Device != "TV" {
		t.Fatalf("stopping one session must leave the other device active: %#v", filtered)
	}
}

func TestEndedRecordTrafficRoute(t *testing.T) {
	store, err := openJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	event := playbackEvent{at: now, Session: playbackSession{
		UserID: "one", UserName: "Ada", ItemID: "movie", PlaySessionID: "tv",
	}}
	row := store.apply("playback.started", event)
	app := new(application)
	app.state.Store(&journalRuntime{history: store})
	handle := app.routes()["GET "+routeRoot+"/records/{id}/traffic"]
	request := &sdk.Request{User: &sdk.User{IsAdmin: true}, Params: map[string]string{"id": row.ID}}
	if res := handle(nil, request); res.Status != http.StatusNotFound {
		t.Fatalf("expected 404 for an active record, got %d", res.Status)
	}
	event.at = now.Add(time.Minute)
	store.apply("playback.stopped", event)
	store.setTrafficStatus(row.ID, "pending")
	assertTraffic := func(wantStatus string, wantEstimate float64, wantSource string) {
		t.Helper()
		var result struct {
			TrafficStatus         string  `json:"trafficStatus"`
			TrafficEstimateMB     float64 `json:"trafficEstimateMB"`
			TrafficEstimateSource string  `json:"trafficEstimateSource"`
		}
		res := handle(nil, request)
		if res.Status != http.StatusOK || json.Unmarshal(res.Body, &result) != nil ||
			result.TrafficStatus != wantStatus || result.TrafficEstimateMB != wantEstimate ||
			result.TrafficEstimateSource != wantSource {
			t.Fatalf("unexpected traffic response (%d): %s", res.Status, res.Body)
		}
	}
	assertTraffic("pending", 0, "")
	store.saveTrafficEstimates(map[string]float64{row.ID: 256}, "account_split")
	assertTraffic("", 256, "account_split")
}

func TestManifestAndAdminRoutes(t *testing.T) {
	body, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Routes []struct{ Method, Path, Auth string }
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	routes := (&application{}).routes()
	if len(routes) != len(manifest.Routes) {
		t.Fatalf("routes differ from manifest: %d vs %d", len(routes), len(manifest.Routes))
	}
	for _, route := range manifest.Routes {
		handler, found := routes[route.Method+" "+route.Path]
		if !found || route.Auth != "admin" {
			t.Fatalf("manifest has unknown or non-admin route: %#v", route)
		}
		var statuses []int
		for _, user := range []*sdk.User{nil, {ID: "normal"}} {
			statuses = append(statuses, handler(nil, &sdk.Request{User: user}).Status)
		}
		if !reflect.DeepEqual(statuses, []int{401, 403}) {
			t.Fatalf("unexpected authorization responses on %s: %v", route.Path, statuses)
		}
	}
}

func TestPageSupportsCompatibilityPaths(t *testing.T) {
	for _, prefix := range []string{"", "/emby", "/mediabrowser"} {
		path := prefix + routeRoot
		response := servePage(nil, &sdk.Request{OriginalPath: path})
		if response.Status != http.StatusOK ||
			!strings.Contains(string(response.Body), `<base href="`+path+`/">`) ||
			!strings.Contains(response.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("page not anchored at %q with a same-origin policy", path)
		}
	}
}

func TestPageEmbedsPluginVersionWithoutLeavingTemplateMarker(t *testing.T) {
	response := serveHTML(routeRoot+"/", "", "index.html", "v0.2.26")
	if response.Status != http.StatusOK ||
		!strings.Contains(string(response.Body), `id="pluginVersion" class="plugin-version" aria-label="当前插件版本">v0.2.26</span>`) ||
		strings.Contains(string(response.Body), "{{PLUGIN_VERSION}}") {
		t.Fatalf("page did not embed the running plugin version: %s", response.Body)
	}
}
