package main

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Only these explicit projections cross from NextEmby into the browser.
// In particular, response envelopes are never forwarded directly.
func projectAgentRead(name string, document any, secrets ...string) (any, bool) {
	outer, _ := document.(map[string]any)
	if name == "users-list" {
		return agentUsers(outer, secrets...)
	}
	if data, wrapped := outer["data"]; wrapped {
		document = data
	}
	switch name {
	case "sys-stats":
		fields, ok := document.(map[string]any)
		if !ok {
			return nil, false
		}
		result := agentSelected(fields, nil, []string{"cpu", "ram", "ram_physical_mb"}, nil, secrets...)
		for key, values := range map[string][]string{"disk": {"used", "total"}, "net": {"down", "up"}} {
			if nested, ok := fields[key].(map[string]any); ok {
				result[key] = agentSelected(nested, nil, values, nil, secrets...)
			}
		}
		return result, len(result) > 0
	case "active-sessions", "cache":
		items, ok := document.([]any)
		if !ok {
			return nil, false
		}
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			fields, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if name == "active-sessions" {
				if row := agentSession(fields, secrets...); row != nil {
					result = append(result, row)
				}
			} else {
				result = append(result, agentSelected(fields,
					[]string{"user", "file_name", "provider_account_name"},
					[]string{"expires_in"},
					[]string{"is_mismatch"}, secrets...))
			}
		}
		return result, true
	}
	return nil, false
}

func agentSession(fields map[string]any, secrets ...string) map[string]any {
	result := agentSelected(fields,
		[]string{"item_name", "series_name", "item_type", "media_type", "user_name", "device_name", "client_name", "client", "season_name", "episode_title", "playback_hint_title"},
		[]string{"position_ticks", "run_time_ticks", "percentage", "index_number", "parent_index_number",
			"playback_hint_percentage", "playback_hint_position_ticks", "playback_hint_duration_ticks"},
		[]string{"is_paused", "is_virtual", "is_download", "is_over_limit", "is_hint_session"}, secrets...)
	if sessionID := agentSafeID(fields["session_id"], secrets...); agentSessionID(sessionID) {
		result["session_id"] = sessionID
	}
	for _, key := range []string{"item_id", "user_id"} {
		if id := agentSafeID(fields[key], secrets...); id != "" {
			result[key] = id
		}
	}
	if version := agentAvatarVersion(fields["avatar_version"]); version != "" {
		result["avatar_version"] = version
	}
	mediaInfo, _ := fields["media_info"].(map[string]any)
	upstream := nextEmbySession{
		Location:   agentSafeText(fields["location"], secrets...),
		SourceTag:  agentJSONField(fields["source_tag"]),
		Mode:       agentJSONField(fields["playback_mode"]),
		AppVersion: agentJSONField(agentSafeText(fields["app_version"], secrets...)),
		Bitrate:    agentJSONField(fields["bitrate_mbps"]),
		Limit:      agentJSONField(fields["allocated_limit_mbps"]),
		Speed:      agentJSONField(fields["speed"]),
		MediaInfo:  agentJSONField(map[string]any{"bitrate_mbps": mediaInfo["bitrate_mbps"]}),
	}
	observed := upstream.observation()
	if observed.city != "" {
		result["location"] = observed.city
	}
	if observed.playback.Source != "" {
		result["source_tag"] = observed.playback.Source
	}
	if observed.playback.Mode != "" {
		result["playback_mode"] = observed.playback.Mode
	}
	if observed.playback.AppVersion != "" {
		result["app_version"] = observed.playback.AppVersion
	}
	if observed.playback.BitrateMbps > 0 {
		result["bitrate_mbps"] = observed.playback.BitrateMbps
	}
	if observed.playback.LimitMbps > 0 {
		result["allocated_limit_mbps"] = observed.playback.LimitMbps
	}
	if observed.playback.Speed != "" {
		result["speed"] = observed.playback.Speed
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

type agentUserList struct {
	Users            []map[string]any `json:"users"`
	Total            int64            `json:"total"`
	TrafficAvailable *bool            `json:"trafficAvailable,omitempty"`
}

func agentUsers(outer map[string]any, secrets ...string) (agentUserList, bool) {
	if outer == nil {
		return agentUserList{}, false
	}
	accounts := outer
	if data, wrapped := outer["data"]; wrapped {
		var ok bool
		accounts, ok = data.(map[string]any)
		if !ok {
			return agentUserList{}, false
		}
	}
	names := make([]string, 0, len(accounts))
	for name, raw := range accounts {
		if _, ok := raw.(map[string]any); ok && agentSafeText(name, secrets...) != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	users := make([]map[string]any, 0, len(names))
	for _, username := range names {
		account := accounts[username].(map[string]any)
		row := agentSelected(account,
			[]string{"remark", "expiry_date", "add_date", "template"},
			[]string{"max_concurrent"},
			[]string{"is_banned", "is_disabled", "is_expired", "is_temporary", "is_valid", "is_captain"}, secrets...)
		row["username"] = username
		if id := agentSafeID(account["emby_id"], secrets...); validIdentifier(id) {
			row["emby_id"] = id
		}
		if version := agentAvatarVersion(account["avatar_version"]); version != "" {
			row["avatar_version"] = version
		}
		if stats, ok := account["stats"].(map[string]any); ok {
			allowed := agentSelected(stats,
				[]string{"dur_1d_str", "dur_30d_str", "traf_1d_str", "traf_7d_str", "traf_30d_str", "last_active"},
				[]string{"count_24h", "count_30d", "score"}, nil, secrets...)
			if len(allowed) > 0 {
				row["stats"] = allowed
			}
		}
		users = append(users, row)
	}
	total := int64(len(users))
	if number, ok := outer["total"].(json.Number); ok {
		if count, err := number.Int64(); err == nil && count >= total && count <= 1_000_000_000 {
			total = count
		}
	}
	return agentUserList{Users: users, Total: total}, true
}

func agentSelected(fields map[string]any, text, numbers, flags []string, secrets ...string) map[string]any {
	result := make(map[string]any)
	for _, key := range text {
		if value := agentSafeText(fields[key], secrets...); value != "" {
			result[key] = value
		}
	}
	for _, key := range numbers {
		if value, ok := agentSafeNumber(fields[key]); ok {
			result[key] = value
		}
	}
	for _, key := range flags {
		if value, ok := fields[key].(bool); ok {
			result[key] = value
		}
	}
	return result
}

func agentSafeText(value any, secrets ...string) string {
	text, ok := value.(string)
	if !ok || len(text) > 512 || strings.IndexFunc(text, unicode.IsControl) >= 0 ||
		strings.Contains(text, "://") {
		return ""
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(text, secret) {
			return ""
		}
	}
	lower := strings.ToLower(text)
	for _, marker := range []string{"bearer ", "api_key=", "access_token=", "seid=", "cid=", "kid=", "uid="} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}
	return text
}

func agentSafeID(value any, secrets ...string) string {
	if number, ok := value.(json.Number); ok {
		if _, err := number.Int64(); err != nil {
			return ""
		}
		return agentSafeText(string(number), secrets...)
	}
	return agentSafeText(value, secrets...)
}

func agentSafeNumber(value any) (json.Number, bool) {
	var text string
	switch raw := value.(type) {
	case json.Number:
		text = string(raw)
	case string:
		text = strings.TrimSpace(raw)
	default:
		return "", false
	}
	if len(text) == 0 || len(text) > 32 || !json.Valid([]byte(text)) {
		return "", false
	}
	number, err := strconv.ParseFloat(text, 64)
	return json.Number(text), err == nil && number >= 0 && number <= 1e18
}

func agentJSONField(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}
