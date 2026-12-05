package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAdminSessionRefreshAndAccountTraffic(t *testing.T) {
	var logins, lists, writes atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("admin mode sent a Bearer key")
		}
		if r.URL.Path == "/prefix/api/admin/login" {
			var credentials map[string]string
			err := json.NewDecoder(r.Body).Decode(&credentials)
			if err != nil || r.Method != http.MethodPost || credentials["username"] != "operator" || credentials["password"] != "test-console-password" {
				t.Error("unexpected administrator login")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			value := "current"
			if logins.Add(1) == 1 {
				value = "expired"
			}
			http.SetCookie(w, &http.Cookie{Name: "web_session", Value: value, Path: "/prefix/", HttpOnly: true})
			_, _ = io.WriteString(w, `{"redirect":"/#/statistics"}`)
			return
		}
		session, err := r.Cookie("web_session")
		if err != nil || session.Value != "current" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/prefix/api/users/list":
			lists.Add(1)
			if r.URL.Query().Get("pageSize") != "100" {
				t.Error("missing requested page size")
			}
			if r.URL.Query().Get("page") == "1" {
				_, _ = io.WriteString(w, `{"total":2,"data":{"Ada":{"stats":{"traf_1d_str":"1 GB"},"remark":"test-console-password"}}}`)
			} else {
				_, _ = io.WriteString(w, `{"total":2,"data":{"Bo":{}}}`)
			}
		case "/prefix/api/stats":
			_, _ = io.WriteString(w, `{"user_activities":{"users":{"Ada":{"traf_1d":0,"traf_7d":2048,"traf_30d":1048576,"last_ip":"private-ip"},"Bo":{"traf_1d":"123.4567","traf_7d":-5},"Other":{"traf_7d":512}}}}`)
		case "/prefix/api/active_sessions":
			_, _ = io.WriteString(w, `[{"session_id":"example","item_id":"123","location":"成都"}]`)
		case "/prefix/api/restart":
			writes.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	config := nextEmbyConfig{
		base: upstream.URL + "/prefix", endpoint: upstream.URL + "/prefix/api/active_sessions",
		token: "legacy-key", adminUsername: "operator", adminPassword: "test-console-password",
	}
	session := newAdminSession(newNextEmbyClient())
	do := func(r *http.Request) (*http.Response, error) { return session.do(r, config) }
	ctx := context.Background()
	result := executeAgent(ctx, do, config, "users-list", agentOperations["users-list"], nil)
	payload := string(result.Body)
	for _, field := range []string{`"total":2`, `"trafficAvailable":true`, `"traf_1d_str":"0.0 MB"`, `"traf_7d_str":"2.0 GB"`, `"traf_30d_str":"1.0 TB"`, `"username":"Bo"`} {
		if !strings.Contains(payload, field) {
			t.Errorf("missing %s in %s", field, payload)
		}
	}
	for _, value := range []string{"test-console-password", "private-ip", "Other", "web_session"} {
		if strings.Contains(payload, value) {
			t.Errorf("unprojected value found in response: %s", value)
		}
	}
	if result.Status != http.StatusOK || lists.Load() != 2 || logins.Load() != 2 {
		t.Fatalf("unexpected directory result: status=%d pages=%d logins=%d", result.Status, lists.Load(), logins.Load())
	}
	var traffic struct {
		Data struct {
			Users []struct {
				Username string         `json:"username"`
				Stats    map[string]any `json:"stats"`
			} `json:"users"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&traffic); err != nil || len(traffic.Data.Users) != 2 {
		t.Fatalf("unexpected account traffic: %s (%v)", payload, err)
	}
	ada, bo := traffic.Data.Users[0], traffic.Data.Users[1]
	if ada.Username != "Ada" || ada.Stats["traf_1d"] != json.Number("0") ||
		ada.Stats["traf_7d"] != json.Number("2048") || ada.Stats["traf_30d"] != json.Number("1048576") {
		t.Errorf("Ada should have her own numeric MB amounts including zero: %+v", ada)
	}
	if bo.Username != "Bo" || bo.Stats["traf_1d"] != json.Number("123.4567") {
		t.Errorf("Bo should have his own unrounded MB amount: %+v", bo)
	}
	for _, key := range []string{"traf_7d", "traf_30d"} {
		if _, present := bo.Stats[key]; present {
			t.Errorf("Bo unexpectedly has %s: %+v", key, bo.Stats)
		}
	}
	sessions, err := loadNextEmbySessions(ctx, do, config)
	if err != nil || len(sessions) != 1 || sessions[0].Location != "成都" || logins.Load() != 2 {
		t.Fatal("active playback did not reuse the administrator session")
	}
	result = executeAgent(ctx, do, config, "restart", agentOperations["restart"], []byte("{}"))
	if result.Status != http.StatusBadGateway || writes.Load() != 1 || logins.Load() != 2 {
		t.Fatal("a rejected write must not trigger automatic login or replay")
	}
}

func TestAdminLoginDoesNotFollowRedirect(t *testing.T) {
	var received atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received.Store(true) }))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	config := nextEmbyConfig{base: upstream.URL, adminUsername: "operator", adminPassword: "local-fixture"}
	session := newAdminSession(upstream.Client())
	req, err := http.NewRequest(http.MethodGet, upstream.URL+"/api/stats", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.do(req, config); err != errAdminLogin || received.Load() {
		t.Fatal("administrator login followed a redirect")
	}
}
