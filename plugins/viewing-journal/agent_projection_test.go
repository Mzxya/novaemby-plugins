package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAgentSessionProjectionPreservesDisplayDataWithoutActionID(t *testing.T) {
	document, err := parseAgentJSON([]byte(`{"data":[
		{"session_id":"session-a","user_id":9007199254740993,"item_id":9007199254740994,"playback_hint_title":"并发超限",
		 "playback_hint_percentage":"25","playback_hint_position_ticks":75000000,"playback_hint_duration_ticks":"300000000",
		 "is_hint_session":true,"cookies":"private-marker","remote_end_point":"192.0.2.1","poster_url":"https://example.test/private-marker"},
		{"session_id":"unsafe/action","user_id":"viewer-a","item_name":"正在播放","is_paused":false},
		{"user_name":"无会话标识","location":"杭州"},
		{"session_id":"private-marker-invalid","user_id":"access_token=private","playback_hint_title":"https://example.test/private-marker",
		 "playback_hint_percentage":{},"playback_hint_position_ticks":-1,"raw_ua":"private-marker"},
		null
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	projected, ok := projectAgentRead("active-sessions", document, "private-marker")
	if !ok {
		t.Fatal("active session response was rejected")
	}
	want := []map[string]any{
		{
			"session_id":                   "session-a",
			"user_id":                      "9007199254740993",
			"item_id":                      "9007199254740994",
			"playback_hint_title":          "并发超限",
			"playback_hint_percentage":     json.Number("25"),
			"playback_hint_position_ticks": json.Number("75000000"),
			"playback_hint_duration_ticks": json.Number("300000000"),
			"is_hint_session":              true,
		},
		{"user_id": "viewer-a", "item_name": "正在播放", "is_paused": false},
		{"user_name": "无会话标识", "location": "杭州"},
	}
	if !reflect.DeepEqual(projected, want) {
		t.Fatalf("got %#v, want %#v", projected, want)
	}
}
