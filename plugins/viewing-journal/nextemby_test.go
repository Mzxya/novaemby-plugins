package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

func TestNextEmbyConfigValidation(t *testing.T) {
	if config, err := readNextEmbyConfig(sdk.Config{}); err != nil || config.endpoint != "" {
		t.Fatal("empty config should disable the integration")
	}
	for _, values := range []sdk.Config{
		{"nextEmbyURL": "https://media.example"},
		{"nextEmbyToken": "agent-key"},
		{"nextEmbyURL": "https://media.example", "nextEmbyAdminUsername": "operator"},
		{"nextEmbyURL": "https://media.example", "nextEmbyAdminPassword": "password"},
		{"nextEmbyURL": "file:///var/data", "nextEmbyToken": "agent-key"},
		{"nextEmbyURL": "https://user:pass@media.example", "nextEmbyToken": "agent-key"},
		{"nextEmbyURL": "https://media.example?key=secret", "nextEmbyToken": "agent-key"},
		{"nextEmbyURL": "https://media.example#section", "nextEmbyToken": "agent-key"},
		{"nextEmbyURL": "https://media.example", "nextEmbyToken": "agent-key\r\nExtra: header"},
	} {
		if _, err := readNextEmbyConfig(values); err == nil {
			t.Fatal("invalid address or token unexpectedly accepted")
		}
	}
	config, err := readNextEmbyConfig(sdk.Config{
		"nextEmbyURL": "http://nextemby:8091", "nextEmbyAdminUsername": "operator", "nextEmbyAdminPassword": " pass ",
	})
	if err != nil || !config.hasAdmin() || config.token != "" || config.adminPassword != " pass " {
		t.Fatal("administrator-only configuration must preserve the exact password")
	}
}

func TestNextEmbyAuthenticatedReadOverHTTPS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/prefix/api/active_sessions" || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer agent-key" || r.Header.Get("Accept") != "application/json" || r.TLS == nil {
			t.Error("request did not use the fixed read endpoint and Bearer credential over TLS")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[{"session_id":"one","item_id":9007199254740993,"location":" 苏州 ","remote_end_point":"198.51.100.7","is_virtual":false}]`))
	}))
	defer server.Close()
	config, err := readNextEmbyConfig(sdk.Config{"nextEmbyURL": server.URL + "/prefix/", "nextEmbyToken": "agent-key"})
	if err != nil {
		t.Fatal(err)
	}
	client := newNextEmbyClient()
	client.Transport = server.Client().Transport
	defer client.CloseIdleConnections()
	sessions, err := loadNextEmbySessions(context.Background(), client.Do, config)
	if err != nil || len(sessions) != 1 || sessions[0].ItemID.String() != "9007199254740993" || sessions[0].city() != "苏州" {
		t.Fatalf("wrong sessions: %#v %v", sessions, err)
	}
}

func TestNextEmbyRedirectDoesNotForwardCredentials(t *testing.T) {
	var redirectFollowed atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectFollowed.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer agent-key" {
			t.Error("read server did not receive its configured credential")
		}
		http.Redirect(w, r, destination.URL+"/forward", http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	config, err := readNextEmbyConfig(sdk.Config{"nextEmbyURL": source.URL, "nextEmbyToken": "agent-key"})
	if err != nil {
		t.Fatal(err)
	}
	client := newNextEmbyClient()
	defer client.CloseIdleConnections()
	if _, err := loadNextEmbySessions(context.Background(), client.Do, config); err == nil || redirectFollowed.Load() {
		t.Fatal("client followed an upstream redirect")
	}
}

func TestNextEmbyObservationMatching(t *testing.T) {
	target := nextEmbyTarget{id: "row", session: "session", item: "media", userID: "internal", userName: "Ada", device: "TV", client: "Infuse"}
	observation := nextEmbySession{SessionID: "session", ItemID: "media", UserID: "external",
		UserName: "Ada", DeviceName: "TV", ClientName: "Infuse", Location: " 南京 "}
	for _, tc := range []struct {
		name string
		edit func(*nextEmbySession)
		city string
	}{
		{"verified session exact item", func(_ *nextEmbySession) {}, "南京"},
		{"unique item user and device fallback", func(r *nextEmbySession) { r.SessionID = "external-session" }, "南京"},
		{"conflicting account case", func(r *nextEmbySession) { r.UserName = "ada" }, ""},
		{"session is insufficient without matching item", func(r *nextEmbySession) { r.ItemID = "other" }, ""},
		{"anonymous fallback needs exact account id", func(r *nextEmbySession) { r.SessionID, r.UserName = "other", "" }, ""},
		{"empty account can use equal id", func(r *nextEmbySession) { r.SessionID, r.UserName, r.UserID = "other", "", "internal" }, "南京"},
		{"contradictory device", func(r *nextEmbySession) { r.DeviceName = "Phone" }, ""},
		{"contradictory client", func(r *nextEmbySession) { r.ClientName = "Emby" }, ""},
		{"download excluded", func(r *nextEmbySession) { r.Download = true }, ""},
		{"virtual session still eligible with exact fallback evidence", func(r *nextEmbySession) { r.Virtual = true }, "南京"},
		{"virtual session cannot use an exact session shortcut", func(r *nextEmbySession) { r.Virtual, r.DeviceName = true, "" }, ""},
		{"raw endpoint never copied", func(r *nextEmbySession) { r.Location = " 南京 [2001:db8::17]:1234 " }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := observation
			tc.edit(&remote)
			got := matchNextEmby([]nextEmbyTarget{target}, []nextEmbySession{remote})[target.id].city
			if got != tc.city {
				t.Fatalf("matched city = %q, want %q", got, tc.city)
			}
		})
	}

	duplicate := observation
	duplicate.Location = ""
	if got := matchNextEmby([]nextEmbyTarget{target}, []nextEmbySession{observation, duplicate}); len(got) != 0 {
		t.Fatal("two plausible observations are ambiguous even if only one provides a city")
	}
	fallback := observation
	fallback.SessionID = "other"
	second := target
	second.id, second.session = "second-row", "second-session"
	if got := matchNextEmby([]nextEmbyTarget{target, second}, []nextEmbySession{fallback}); len(got) != 0 {
		t.Fatal("one fallback observation cannot be assigned to two local rows")
	}
	if got := matchNextEmby([]nextEmbyTarget{target, second}, []nextEmbySession{observation}); !reflect.DeepEqual(got, map[string]nextEmbyObservation{"row": {city: "南京"}}) {
		t.Fatal("verified session must resolve before weaker fallback")
	}
}

func TestNextEmbyObservationUsesVerifiedOptionalFields(t *testing.T) {
	var remote nextEmbySession
	body := `{
		"session_id":"one","item_id":"media","location":" 北京 ",
		"bitrate_mbps":"?","media_info":{"bitrate_mbps":" 24.75 "},"allocated_limit_mbps":80,
		"source_tag":" P2P ","playback_mode":"omni","app_version":"8.0.2 (beta)",
		"remote_end_point":"203.0.113.2:443","speed":2000,"bytes":2000
	}`
	if err := json.Unmarshal([]byte(body), &remote); err != nil {
		t.Fatal(err)
	}
	want := nextEmbyObservation{city: "北京", playback: nextEmbyPlayback{
		BitrateMbps: 24.75, LimitMbps: 80, Speed: "2000", Source: "P2P", Mode: "omni", AppVersion: "8.0.2 (beta)",
	}}
	if got := remote.observation(); got != want {
		t.Fatalf("observation = %#v, want %#v", got, want)
	}
	if err := json.Unmarshal([]byte(`{"bitrate_mbps":14.2,"media_info":{"bitrate_mbps":7},"source_tag":"unverified","playback_mode":"unknown","app_version":"192.0.2.1"}`), &remote); err != nil {
		t.Fatal(err)
	}
	if got := remote.observation().playback; got.BitrateMbps != 14.2 || got.Source != "" || got.Mode != "" || got.AppVersion != "" {
		t.Fatalf("direct rate or source validation failed: %#v", got)
	}
}

func TestNextEmbySpeedPreservesSafeValuesAndRejectsOtherData(t *testing.T) {
	for raw, want := range map[string]string{
		"2000": "2000", `"2.5 MB/s"`: "2.5 MB/s", `"0.5x"`: "0.5x", "0": "0",
		"null": "", "true": "", `"NaN"`: "", `"https://private.example"`: "", `"203.0.113.1"`: "",
		"1e13": "", "1e350": "",
	} {
		if got := nextEmbySpeed(json.RawMessage(raw)); got != want {
			t.Errorf("nextEmbySpeed(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestNextEmbyRatesRejectMissingInvalidAndOutOfRangeValues(t *testing.T) {
	for raw, want := range map[string]float64{
		"42": 42, `"12.5"`: 12.5, "1e2": 100, "1000000": 1000000,
		"": 0, "null": 0, `""`: 0, `"?"`: 0, "true": 0, "0": 0, "-1": 0,
		`" 7 Mbps "`: 0, `"NaN"`: 0, `"Infinity"`: 0,
		"1000000.1": 0, "1e350": 0, "[15]": 0, `{"rate":12}`: 0,
	} {
		if got := nextEmbyMbps(json.RawMessage(raw)); got != want {
			t.Errorf("rate %q = %v, want %v", raw, got, want)
		}
	}
}

func TestCapturedObservationsPersistOnExactActiveRecord(t *testing.T) {
	dir := t.TempDir()
	store, err := openJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 2, 12, 1, 0, 0, time.UTC)
	body := func(session string) string {
		return fmt.Sprintf(`{"Session":{"UserID":1,"UserName":"Ada","ItemID":2,"PlaySessionID":%q,"DeviceName":"TV"}}`, session)
	}
	store.apply("playback.started", testPlayback(t, at, body("first")))
	targets := store.activePlaybacks(at)
	if len(targets) != 1 {
		t.Fatal("new playback is not available for observation")
	}
	store.captureNextEmby(targets[0].id, nextEmbyObservation{city: "成都", playback: nextEmbyPlayback{BitrateMbps: 24, LimitMbps: 60, Source: "ORID"}}, at)
	before := store.rowsAt(at)[0]
	if len(store.activePlaybacks(at)) != 1 {
		t.Fatal("an active playback with a captured city must remain pollable")
	}
	store.captureNextEmby(targets[0].id, nextEmbyObservation{city: "不应覆盖", playback: nextEmbyPlayback{LimitMbps: 80, Mode: "omni", AppVersion: "3.2"}}, at.Add(time.Second))
	if before.NextEmby.LimitMbps != 60 {
		t.Fatal("a previously returned snapshot changed when merging a new observation")
	}
	after := at.Add(time.Minute)
	store.apply("playback.stopped", testPlayback(t, after, body("first")))
	store.apply("playback.started", testPlayback(t, after.Add(time.Second), body("second")))
	store.captureNextEmby(targets[0].id, nextEmbyObservation{playback: nextEmbyPlayback{BitrateMbps: 99}}, after)
	if err := store.save(); err != nil {
		t.Fatal(err)
	}
	persisted, err := openJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	rows := persisted.rowsAt(after.Add(time.Second))
	wantMetadata := nextEmbyPlayback{BitrateMbps: 24, LimitMbps: 80, Source: "ORID", Mode: "omni", AppVersion: "3.2"}
	if len(rows) != 2 || rows[1].PlaybackCity != "成都" || rows[0].PlaybackCity != "" || rows[0].NextEmby != nil ||
		rows[1].NextEmby == nil || *rows[1].NextEmby != wantMetadata {
		t.Fatalf("data was lost, erased by a partial poll, or moved to another record: %#v", rows)
	}
	if len(persisted.activePlaybacks(after.Add(time.Second))) != 0 {
		t.Fatal("history loaded from disk must not trigger telemetry requests until observed live")
	}
	persisted.apply("playback.progress", testPlayback(t, after.Add(2*time.Second), body("second")))
	if len(persisted.activePlaybacks(after.Add(2*time.Second))) != 1 {
		t.Fatal("a newly observed progress event should make the playback eligible")
	}
	raw, err := json.Marshal(rows[1])
	if err != nil {
		t.Fatal(err)
	}
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil || shape["playbackCity"] != "成都" ||
		!reflect.DeepEqual(shape["nextEmby"], map[string]any{
			"bitrateMbps": float64(24), "limitMbps": float64(80), "source": "ORID", "mode": "omni", "appVersion": "3.2",
		}) {
		t.Fatal("observations are absent from the row response")
	}
}
