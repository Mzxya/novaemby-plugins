package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

func readNextEmbyAdminUsers(ctx context.Context, do nextEmbyRequest, config nextEmbyConfig, listURL *url.URL, users agentUserList) agentUserList {
	// The console returns a paginated user directory, even when the first
	// page happens to contain every account. Keep partial results usable.
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	seen := make(map[string]struct{}, len(users.Users))
	for _, user := range users.Users {
		seen[user["username"].(string)] = struct{}{}
	}
	for page := 2; page <= 50 && int64(len(seen)) < users.Total; page++ {
		endpoint := *listURL
		query := endpoint.Query()
		query.Set("page", strconv.Itoa(page))
		endpoint.RawQuery = query.Encode()
		batch, ok := agentUsers(readAdminObject(ctx, do, endpoint.String()), config.secrets()...)
		if !ok || len(batch.Users) == 0 {
			break
		}
		before := len(seen)
		for _, user := range batch.Users {
			name := user["username"].(string)
			if _, exists := seen[name]; !exists {
				seen[name] = struct{}{}
				users.Users = append(users.Users, user)
			}
		}
		if len(seen) == before {
			break
		}
	}
	sort.Slice(users.Users, func(i, j int) bool {
		return users.Users[i]["username"].(string) < users.Users[j]["username"].(string)
	})
	accountStats, available := readAccountActivity(ctx, do, config, false)
	users.TrafficAvailable = &available
	if !available {
		return users
	}
	for _, user := range users.Users {
		name := user["username"].(string)
		numbers, ok := accountStats[name].(map[string]any)
		if !ok {
			continue
		}
		summary, _ := user["stats"].(map[string]any)
		if summary == nil {
			summary = make(map[string]any)
			user["stats"] = summary
		}
		for _, field := range []string{"traf_1d", "traf_7d", "traf_30d"} {
			if value, ok := agentSafeNumber(numbers[field]); ok {
				// Keep the reported MB value for ordering and totals.
				summary[field] = value
				// The NextEmby console converts these values in 1024 MB steps.
				amount, _ := value.Float64()
				summary[field+"_str"] = formatAdminTraffic(amount)
			}
		}
	}
	return users
}

func readAccountActivity(ctx context.Context, do nextEmbyRequest, config nextEmbyConfig, refresh bool) (map[string]any, bool) {
	endpoint, err := url.JoinPath(config.base, "api/stats")
	if err != nil {
		return nil, false
	}
	if refresh {
		endpoint += "?refresh=true"
	}
	stats := readAdminObject(ctx, do, endpoint)
	activities, _ := stats["user_activities"].(map[string]any)
	users, ok := activities["users"].(map[string]any)
	return users, ok
}

func readAdminObject(ctx context.Context, do nextEmbyRequest, endpoint string) map[string]any {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	request.Header.Set("Accept", "application/json")
	response, err := do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil
	}
	document, err := parseAgentJSON(raw)
	if err != nil || rejectedByAgent(document) {
		return nil
	}
	fields, _ := document.(map[string]any)
	return fields
}

func formatAdminTraffic(megabytes float64) string {
	units := [...]string{"MB", "GB", "TB"}
	i := 0
	for ; i < len(units)-1 && megabytes >= 1024; i++ {
		megabytes /= 1024
	}
	return strconv.FormatFloat(megabytes, 'f', 1, 64) + " " + units[i]
}
