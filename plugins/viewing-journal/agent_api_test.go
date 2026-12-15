package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

func testAgentConfig(t *testing.T, service string) nextEmbyConfig {
	t.Helper()
	config, err := readNextEmbyConfig(sdk.Config{
		"nextEmbyURL": service, "nextEmbyToken": "test-agent-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func TestAllAgentOperationsUseOnlyDocumentedMethodsAndPayloads(t *testing.T) {
	tests := []struct {
		name, method, path, input, output string
	}{
		{"sys-stats", "GET", "api/sys_stats", "", `{"cpu":10,"ram":4}`},
		{"active-sessions", "GET", "api/active_sessions", "", "[]"},
		{"users-list", "GET", "api/users/list", "", `{"status":"success","data":{},"total":0}`},
		{"cache", "GET", "api/cache/list", "", "[]"},
		{"users-create", "POST", "api/users", `{"user":"Ada","password":"secret","cookies":"example","expiry_date":"2099-12-31"}`, ""},
		{"user-settings", "POST", "api/user/update_settings", `{"cookies":"example","cache_path":"缓存"}`, ""},
		{"user-remark", "POST", "api/users/remark", `{"username":"Ada","remark":""}`, ""},
		{"user-edit", "POST", "api/user/edit_info", `{"username":"Ada","password":null}`, ""},
		{"user-expiry", "POST", "api/users/batch_expiry", `{"users":[{"username":"Ada","expiry_date":"2026-12-31"}]}`, ""},
		{"user-ban", "POST", "api/users/ban", `{"username":"Ada","is_banned":false}`, ""},
		{"user-delete", "POST", "api/users/batch_delete", `{"usernames":["Ada","Lee"],"sync_emby":false}`, ""},
		{"user-approve", "POST", "api/users/batch_approve", `{"users":[{"user":"Ada","cookies":"example"}]}`, ""},
		{"admin-password", "POST", "api/admin/reset_password", `{"username":"admin","old_cookies":"example","password":"new secret"}`, ""},
		{"master-cookie", "POST", "api/config/update_master_cookie", `{"cookie":"example"}`, ""},
		{"drive-check", "POST", "api/system/check_admin_drive", `{"force":true}`, ""},
		{"user-group", "POST", "api/system/update_user_group", `{"overclock_mode":true,"expire_days":0}`, ""},
		{"session-kill", "POST", "api/session/kill/virtual_2:test%20player%252F1", `{"session_id":"virtual_2:test player%2F1"}`, ""},
		{"notification-test", "POST", "api/notification/test", `{"proxy_url":""}`, ""},
		{"system-settings", "POST", "api/system/settings", `{"system":{"enable_ip_lock":false}}`, ""},
		{"restart", "POST", "api/restart", `{}`, ""},
	}
	if len(tests) != len(agentOperations) {
		t.Fatalf("operation list changed: %d instead of %d", len(agentOperations), len(tests))
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != tc.method || r.URL.EscapedPath() != "/prefix/"+tc.path || r.URL.RawQuery != "" ||
					r.Header.Get("Authorization") != "Bearer test-agent-secret" || r.Header.Get("Accept") != "application/json" ||
					r.Header.Get("Cookie") != "" || r.Header.Get("X-Nova-CSRF") != "" {
					t.Errorf("incorrect upstream %s request for %s", r.Method, r.URL.EscapedPath())
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error("could not read the upstream body")
				}
				if tc.method == "GET" || tc.name == "session-kill" {
					if len(raw) != 0 || r.Header.Get("Content-Type") != "" {
						t.Error("bodyless operation sent a body")
					}
				} else {
					got, gotErr := parseAgentJSON(raw)
					want, wantErr := parseAgentJSON([]byte(tc.input))
					if gotErr != nil || wantErr != nil || !reflect.DeepEqual(got, want) ||
						r.Header.Get("Content-Type") != "application/json" {
						t.Error("wrong field shape or JSON content type")
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.output != "" {
					_, _ = io.WriteString(w, tc.output)
				} else {
					_, _ = io.WriteString(w, `{"status":"success","count":1,"password":"never echo this"}`)
				}
			}))
			defer server.Close()
			client := newNextEmbyClient()
			defer client.CloseIdleConnections()
			operation, found := agentOperations[tc.name]
			if !found {
				t.Fatal("missing operation")
			}
			response := executeAgent(context.Background(), client.Do, testAgentConfig(t, server.URL+"/prefix"), tc.name, operation, []byte(tc.input))
			if response.Status != http.StatusOK || calls.Load() != 1 || strings.Contains(string(response.Body), "never echo this") {
				t.Fatalf("unexpected result %d %s with %d calls", response.Status, response.Body, calls.Load())
			}
			if tc.method == "POST" && !strings.Contains(string(response.Body), `"count":1`) {
				t.Fatalf("safe mutation result lacks the count: %s", response.Body)
			}
		})
	}
}

func TestAgentMethodsAndAuthorization(t *testing.T) {
	app := &application{}
	path := routeRoot + "/agent-api/{operation}"
	for _, method := range []string{"GET", "POST"} {
		handler := app.routes()[method+" "+path]
		for _, tc := range []struct {
			user *sdk.User
			want int
		}{{nil, 401}, {&sdk.User{ID: "member"}, 403}} {
			response := handler(nil, &sdk.Request{
				Method: method, Params: map[string]string{"operation": "status"}, User: tc.user,
			})
			if response.Status != tc.want {
				t.Fatalf("%s agent route gave %d, want %d", method, response.Status, tc.want)
			}
		}
	}
	for _, tc := range []struct {
		method, operation, allow string
		status                   int
	}{
		{"GET", "status", "", 200}, {"POST", "status", "GET", 405},
		{"GET", "user-ban", "POST", 405}, {"POST", "sys-stats", "GET", 405},
		{"GET", "../api", "", 404}, {"POST", "users-list/extra", "", 404},
		{"GET", "sys-stats", "", 503},
	} {
		r := &sdk.Request{Method: tc.method, Params: map[string]string{"operation": tc.operation}, User: &sdk.User{ID: "admin", IsAdmin: true}}
		response := app.routes()[tc.method+" "+path](nil, r)
		if response.Status != tc.status || response.Header.Get("Allow") != tc.allow {
			t.Fatalf("%s %s returned %d, want %d", tc.method, tc.operation, response.Status, tc.status)
		}
		if tc.operation == "status" && tc.method == "GET" && string(response.Body) != `{"data":{"adminConfigured":false,"agentConfigured":false,"configured":false}}` {
			t.Fatalf("status must not return configuration or credentials: %s", response.Body)
		}
	}
}

func TestAgentPageAndAssetsUseThePluginPrefix(t *testing.T) {
	admin := &sdk.User{ID: "admin", IsAdmin: true}
	routes := (&application{}).routes()
	for _, prefix := range []string{"", "/emby", "/mediabrowser"} {
		base := prefix + routeRoot
		response := routes["GET "+routeRoot+"/nextemby"](nil, &sdk.Request{
			OriginalPath: base + "/nextemby", User: admin,
		})
		if response.Status != http.StatusOK ||
			!strings.Contains(string(response.Body), `<base href="`+base+`/">`) ||
			!strings.Contains(response.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("agent page is not mounted at the correct base %q", base)
		}
	}
	for name, mediaType := range map[string]string{"agent.js": "text/javascript", "agent.css": "text/css"} {
		response := routes["GET "+routeRoot+"/"+name](nil, &sdk.Request{User: admin})
		if response.Status != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), mediaType) || len(response.Body) == 0 {
			t.Fatalf("agent asset %s was not served at the correct MIME type", name)
		}
	}
}

func TestInvalidAgentBodiesAreNeverForwarded(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := newNextEmbyClient()
	defer client.CloseIdleConnections()
	for _, tc := range []struct{ operation, body string }{
		{"user-settings", `{}`},
		{"user-settings", `{"username":"unsupported-selector","cookies":"123"}`},
		{"user-ban", `{"username":"Ada","is_banned":"false"}`},
		{"user-ban", `{"username":"Ada"}`},
		{"user-delete", `{"usernames":[],"sync_emby":true}`},
		{"user-expiry", `{"users":[{"username":"Ada","expiry_date":"2026-02-30"}]}`},
		{"user-expiry", `{"users":[{"username":"Ada","expiry_date":"2026-12-02","admin":true}]}`},
		{"user-group", `{"overclock_mode":true,"expire_days":-1}`},
		{"user-group", `{"overclock_mode":true,"expire_days":1e30}`},
		{"system-settings", `{"system":{}}`},
		{"system-settings", `{"system":{"enable_group_chat":true}}`},
		{"system-settings", `{"system":{"disable_web_access":"false"}}`},
		{"system-settings", `{"system":{"enable_ip_lock":true,"disable_web_access":true}}`},
		{"system-settings", `{"system":{"fallback_on_fail":true}}`},
		{"system-settings", `{"system":{"fallback_on_fail":true,"fallback_for_guest":false,"fallback_small_file":true,"fallback_small_file_size":-1}}`},
		{"system-settings", `{"system":{"fallback_on_fail":true,"fallback_for_guest":false,"fallback_small_file":true,"fallback_small_file_size":1e400}}`},
		{"system-settings", `{"system":{"fallback_on_fail":true,"fallback_for_guest":false,"fallback_small_file":true,"fallback_small_file_size":"150"}}`},
		{"system-settings", `{"system":{"fallback_on_fail":true,"fallback_for_guest":false,"fallback_small_file":true,"fallback_small_file_size":150,"enable_ip_lock":true}}`},
		{"session-kill", `{"session_id":"../evil"}`},
		{"session-kill", `{"session_id":"x\\y"}`},
		{"session-kill", `{"session_id":".."}`},
		{"restart", "null"}, {"restart", "[]"}, {"restart", "{} {}"},
	} {
		response := executeAgent(context.Background(), client.Do, testAgentConfig(t, server.URL), tc.operation, agentOperations[tc.operation], []byte(tc.body))
		if response.Status != http.StatusBadRequest {
			t.Errorf("%s accepted an invalid payload: %d", tc.operation, response.Status)
		}
	}
	response := executeAgent(context.Background(), client.Do, testAgentConfig(t, server.URL), "user-remark", agentOperations["user-remark"], make([]byte, 256<<10+1))
	if response.Status != http.StatusRequestEntityTooLarge || calls.Load() != 0 {
		t.Fatalf("bounded validation failed: %d, calls=%d", response.Status, calls.Load())
	}
}

func TestAgentForwardsVerifiedSystemSettingsShapes(t *testing.T) {
	for _, input := range []string{
		`{"system":{"disable_web_access":false}}`,
		`{"system":{"fallback_for_guest":false,"fallback_on_fail":true,"fallback_small_file":true,"fallback_small_file_size":150.5}}`,
	} {
		do := func(request *http.Request) (*http.Response, error) {
			raw, err := io.ReadAll(request.Body)
			if err != nil || string(raw) != input || request.Method != http.MethodPost || request.URL.Path != "/api/system/settings" {
				t.Errorf("unexpected upstream settings request: %s %s %s, %v", request.Method, request.URL.Path, raw, err)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"success"}`))}, nil
		}
		result := executeAgent(context.Background(), do, testAgentConfig(t, "https://nextemby.example"), "system-settings", agentOperations["system-settings"], []byte(input))
		if result.Status != http.StatusOK {
			t.Fatalf("verified setting rejected: %d %s", result.Status, result.Body)
		}
	}
}

func TestAgentReadProjectionDropsNestedCredentialsAndURLs(t *testing.T) {
	for _, tc := range []struct {
		operation, input string
		required         []string
	}{
		{"sys-stats", `{"cpu":"12.5","ram":50,"disk":{"used":23,"total":100,"password":"private-marker"},"net":{"up":0,"down":4,"token":"private-marker"}}`,
			[]string{`"cpu":12.5`, `"disk":{"total":100,"used":23}`, `"net":{"down":4,"up":0}`}},
		{"active-sessions", `[{"session_id":"session","item_id":9007199254740993,"item_name":"可见片名","remote_end_point":"private-marker","media_info":{"bitrate_mbps":"24.5","unknown":"private-marker"},"raw_ua":"private-marker","poster_url":"https://private-marker","location":"成都","speed":2000}]`,
			[]string{`"session_id":"session"`, `"item_id":"9007199254740993"`, `"bitrate_mbps":24.5`, `"location":"成都"`, `"speed":"2000"`}},
		{"users-list", `{"status":"success","total":2,"data":{"Ada":{"remark":"可见备注","expiry_date":"2026-12-02","cookies":"private-marker","password":"private-marker","stats":{"count_24h":2,"last_ip":"private-marker","dur_1d_str":"5m"}},"Bo":{"remark":"test-agent-secret","is_banned":false}}}`,
			[]string{`"username":"Ada"`, `"remark":"可见备注"`, `"total":2`, `"count_24h":2`, `"is_banned":false`}},
		{"cache", `[{"user":"Ada","file_name":"媒体","provider_account_name":"主账户","key":"private-marker","redirect_url":"https://private-marker","expires_in":"120","is_mismatch":false}]`,
			[]string{`"file_name":"媒体"`, `"expires_in":120`, `"provider_account_name":"主账户"`}},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			doc, err := parseAgentJSON([]byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			payload, ok := projectAgentRead(tc.operation, doc, "test-agent-secret")
			raw, err := json.Marshal(payload)
			body := string(raw)
			if err != nil || !ok || strings.Contains(body, "private-marker") || strings.Contains(body, "test-agent-secret") {
				t.Fatalf("failed to project safe fields: %s", body)
			}
			for _, want := range tc.required {
				if !strings.Contains(body, want) {
					t.Fatalf("safe projection omitted %q: %s", want, body)
				}
			}
		})
	}
}

func TestAgentMutationSignalsValidityWithoutLeakingUpstreamMessages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users", "/api/system/check_admin_drive":
			_, _ = io.WriteString(w, `{"status":"success","valid":false,"message":"raw credential must stay upstream"}`)
		default:
			_, _ = io.WriteString(w, `{"status":"error","error":"raw credential must stay upstream"}`)
		}
	}))
	defer server.Close()
	client := newNextEmbyClient()
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		operation, body, expected string
		status                    int
	}{
		{"users-create", `{"user":"Ada","password":"new"}`, `"valid":false`, 200},
		{"drive-check", `{"force":true}`, `"valid":false`, 200},
		{"restart", `{}`, `"error"`, 502},
	} {
		result := executeAgent(context.Background(), client.Do, testAgentConfig(t, server.URL), tc.operation, agentOperations[tc.operation], []byte(tc.body))
		body := string(result.Body)
		if result.Status != tc.status || !strings.Contains(body, tc.expected) || strings.Contains(body, "raw credential") {
			t.Fatalf("incorrect sanitized outcome for %s: %d %s", tc.operation, result.Status, body)
		}
	}
}

func TestAgentMutationDistinguishesConfirmationFromHTTP200(t *testing.T) {
	const expiry = `{"users":[{"username":"Ada","expiry_date":"2026-12-31"},{"username":"Lee","expiry_date":"2026-12-31"}]}`
	for _, tc := range []struct {
		name, operation, input, upstream, expected string
		status                                     int
	}{
		{"plain detail", "restart", `{}`, `{"detail":"private-marker"}`, "接口未确认成功", 502},
		{"validation detail", "restart", `{}`, `{"detail":[{"msg":"private-marker"}]}`, "接口未确认成功", 502},
		{"switch without confirmation", "system-settings", `{"system":{"enable_ip_lock":true}}`, `{"message":"private-marker"}`, "未确认操作成功", 502},
		{"switch empty response", "system-settings", `{"system":{"enable_ip_lock":true}}`, "", "未确认操作成功", 502},
		{"switch with confirmation", "system-settings", `{"system":{"enable_ip_lock":true}}`, `{"status":"success","detail":"private-marker"}`, "已接受系统设置更新", 200},
		{"expiry partial count", "user-expiry", expiry, `{"count":1,"message":"private-marker"}`, "已更新 1 个账号，本次提交 2 个", 200},
		{"expiry zero count", "user-expiry", expiry, `{"count":0,"message":"private-marker"}`, "已更新 0 个账号，本次提交 2 个", 200},
		{"bodyless session acknowledgement", "session-kill", `{"session_id":"session"}`, "", "已接受结束会话请求", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			do := func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.upstream))}, nil
			}
			result := executeAgent(context.Background(), do, testAgentConfig(t, "https://nextemby.example"), tc.operation, agentOperations[tc.operation], []byte(tc.input))
			body := string(result.Body)
			if result.Status != tc.status || !strings.Contains(body, tc.expected) || strings.Contains(body, "private-marker") {
				t.Fatalf("incorrect sanitized outcome: %d %s", result.Status, body)
			}
		})
	}
}

func TestAgentRedirectsAndTimeoutsAreNotRetried(t *testing.T) {
	var destinationCalls atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destinationCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer dest.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL+"/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	client := newNextEmbyClient()
	defer client.CloseIdleConnections()
	ctx := context.Background()
	command := agentOperations["restart"]
	result := executeAgent(ctx, client.Do, testAgentConfig(t, redirect.URL), "restart", command, []byte("{}"))
	if result.Status != http.StatusBadGateway || destinationCalls.Load() != 0 {
		t.Fatal("agent mutation followed a redirect")
	}
	var timeoutCalls atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timeoutCalls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer slow.Close()
	client.Timeout = 60 * time.Millisecond
	result = executeAgent(ctx, client.Do, testAgentConfig(t, slow.URL), "restart", command, []byte("{}"))
	if result.Status != http.StatusGatewayTimeout || timeoutCalls.Load() != 1 ||
		!strings.Contains(string(result.Body), "无法确认") {
		t.Fatalf("timeout was not treated as indeterminate: %d %s", result.Status, result.Body)
	}
}
