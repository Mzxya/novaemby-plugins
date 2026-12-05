package main

import (
	"reflect"
	"testing"
	"time"
)

func TestPlaybackTrafficSplitsContinuousEpisodesByAccount(t *testing.T) {
	for _, test := range []struct {
		name    string
		bitrate float64
		want    map[string]float64
	}{
		{"all bitrates", 16, map[string]float64{"1": 60, "2": 240, "3": 50}},
		{"missing bitrate", 0, map[string]float64{"1": 100, "2": 200, "3": 50}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := openJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			traffic := playbackTraffic{wake: make(chan struct{}, 1), report: store.setTrafficStatus, save: store.saveTrafficEstimates}
			config := nextEmbyConfig{adminUsername: "console", adminPassword: "test"}
			start := time.Date(2026, 12, 3, 0, 45, 0, 0, time.UTC)
			event := func(kind, user, name, item string, at time.Time) viewingRow {
				row := store.apply(kind, playbackEvent{at: at, Session: playbackSession{
					UserID: identifier(user), UserName: name, ItemID: identifier(item), PlaySessionID: "tv",
				}})
				traffic.record(config, kind, row, false, at)
				return row
			}
			first := event("playback.started", "one", "Ada", "first", start)
			store.captureNextEmby(first.ID, nextEmbyObservation{playback: nextEmbyPlayback{BitrateMbps: 8}}, start)
			sample := func(at time.Time, a, b string) {
				t.Helper()
				stats := map[string]any{
					"Ada": map[string]any{"traf_1d": a},
					"Bo":  map[string]any{"traf_1d": b},
				}
				traffic.apply(config, traffic.due(config, at), stats, at)
			}
			sample(start.Add(time.Second), "1000", "0")
			firstEnd := start.Add(time.Minute)
			event("playback.stopped", "one", "Ada", "first", firstEnd)
			// A sample started for the first episode must not settle the group
			// after the next episode has started, even if the response is late.
			inFlight := traffic.due(config, firstEnd.Add(trafficSettleDelay))
			secondStart := firstEnd.Add(trafficSettleDelay + time.Second)
			second := event("playback.started", "one", "Ada", "second", secondStart)
			store.captureNextEmby(second.ID, nextEmbyObservation{playback: nextEmbyPlayback{BitrateMbps: test.bitrate}}, secondStart)
			traffic.apply(config, inFlight, map[string]any{"Ada": map[string]any{"traf_1d": "1100"}}, secondStart)
			event("playback.started", "two", "Bo", "other", secondStart)
			sample(secondStart.Add(time.Second), "1100", "50")
			otherEnd := secondStart.Add(time.Minute)
			event("playback.stopped", "two", "Bo", "other", otherEnd)
			sample(otherEnd.Add(trafficSettleDelay), "1150", "100")
			sample(otherEnd.Add(trafficSettleDelay+trafficPoll), "1150", "100")
			if first := store.rows["1"].Row; first.TrafficStatus != "pending" ||
				first.TrafficEstimateSource != "bitrate" || first.TrafficEstimateMB <= 0 {
				t.Fatalf("first episode should show a bitrate estimate while second is active: %#v", first)
			}
			lastEnd := secondStart.Add(2 * time.Minute)
			event("playback.stopped", "one", "Ada", "second", lastEnd)
			sample(lastEnd.Add(trafficSettleDelay), "1300", "100")
			sample(lastEnd.Add(trafficSettleDelay+trafficPoll), "1300", "100")

			if err := store.save(); err != nil {
				t.Fatal(err)
			}
			reopened, err := openJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			got := make(map[string]float64)
			for id, entry := range reopened.rows {
				row := entry.Row
				wantSource := ""
				if row.UserID == "one" {
					wantSource = "account_split"
				}
				if row.TrafficStatus != "" || row.TrafficEstimateSource != wantSource {
					t.Errorf("unexpected traffic source or status: %#v", row)
				}
				got[id] = row.TrafficEstimateMB
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("per-episode traffic = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPlaybackTrafficWaitsForStableSample(t *testing.T) {
	config := nextEmbyConfig{adminUsername: "console", adminPassword: "test"}
	start := time.Date(2026, 12, 3, 0, 45, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	row := viewingRow{ID: "1", UserID: "one", UserName: "Ada", StartedAt: start, EndedAt: &end}
	for _, test := range []struct {
		name, day, week, status string
		want                    float64
	}{
		{"stable", "80", "100", "pending", 60},
		{"no increase", "20", "40", "no_increase", 0},
		{"rolling windows disagree", "80", "101.1", "totals_conflict", 0},
		{"missing account", "", "", "account_unavailable", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var saved float64
			var status string
			traffic := playbackTraffic{
				report: func(_ string, value string) { status = value },
				save:   func(amounts map[string]float64, _ string) { saved = amounts[row.ID] },
			}
			sample := func(at time.Time, day, week string) {
				data := map[string]any{"Ada": map[string]any{"traf_1d": day, "traf_7d": week}}
				traffic.apply(config, traffic.due(config, at), data, at)
			}
			traffic.record(config, "playback.started", row, false, start)
			sample(start, "20", "40")
			traffic.record(config, "playback.stopped", row, false, end)
			sample(end.Add(trafficSettleDelay), test.day, test.week)
			if saved != 0 || status != "pending" {
				t.Fatalf("single sample saved %v and status %q", saved, status)
			}
			sample(end.Add(trafficSettleDelay+trafficPoll), test.day, test.week)
			traffic.due(config, end.Add(trafficEndWindow))
			if saved != test.want || status != test.status {
				t.Fatalf("saved %v and status %q, want %v, %q", saved, status, test.want, test.status)
			}
		})
	}
}

func TestPlaybackTrafficKeepsFailedBaselineSeparateFromNextEpisode(t *testing.T) {
	config := nextEmbyConfig{adminUsername: "console", adminPassword: "test"}
	start := time.Date(2026, 12, 3, 0, 45, 0, 0, time.UTC)
	firstEnd := start.Add(time.Minute)
	first := viewingRow{ID: "1", UserID: "one", UserName: "Ada", StartedAt: start, EndedAt: &firstEnd}
	secondStart := firstEnd.Add(time.Second)
	secondEnd := secondStart.Add(time.Minute)
	second := viewingRow{ID: "2", UserID: "one", UserName: "Ada", StartedAt: secondStart, EndedAt: &secondEnd}
	statuses := make(map[string]string)
	traffic := playbackTraffic{
		report: func(id, status string) { statuses[id] = status },
		save:   func(amounts map[string]float64, _ string) { t.Errorf("unexpected estimate: %v", amounts) },
	}
	traffic.record(config, "playback.started", first, false, start)
	traffic.record(config, "playback.stopped", first, false, firstEnd)
	traffic.record(config, "playback.started", second, false, secondStart)
	if jobs := traffic.due(config, secondStart); len(jobs) != 0 {
		t.Errorf("sampled new baseline inside the first settlement window: %v", jobs)
	}
	traffic.record(config, "playback.stopped", second, false, secondEnd)
	if statuses["1"] != "no_baseline" || statuses["2"] != "no_baseline" {
		t.Fatalf("unexpected statuses: %v", statuses)
	}
}
