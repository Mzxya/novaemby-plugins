package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestAgentAvatarUsesNativeEndpointAndOnlyReturnsRasterImages(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jA0sAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, contentType string
		content           []byte
		upstreamStatus    int
		expectedStatus    int
	}{
		{"png", "text/plain", png, http.StatusOK, http.StatusOK},
		{"svg", "image/svg+xml", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), http.StatusOK, http.StatusNoContent},
		{"oversize", "image/png", make([]byte, maxAvatarBytes+1), http.StatusOK, http.StatusNoContent},
		{"missing", "application/json", []byte("{\"message\":\"private\"}"), http.StatusNotFound, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/next/api/user/avatar/account-1" ||
					r.URL.RawQuery != "t=12" || r.Header.Get("Authorization") != "Bearer test-agent-secret" {
					t.Errorf("unexpected upstream avatar request: %s %s", r.Method, r.URL.RequestURI())
				}
				w.Header().Set("Content-Type", tc.contentType)
				w.Header().Set("Set-Cookie", "private=upstream-only")
				w.WriteHeader(tc.upstreamStatus)
				w.Write(tc.content)
			}))
			defer server.Close()
			config := testAgentConfig(t, server.URL+"/next")
			result := fetchAgentAvatar(context.Background(), server.Client().Do, config, "account-1", "12")
			if result.Status != tc.expectedStatus || result.Header.Get("Set-Cookie") != "" {
				t.Fatalf("unexpected avatar response: %d", result.Status)
			}
			if tc.expectedStatus == http.StatusOK {
				if result.Header.Get("Content-Type") != "image/png" || !reflect.DeepEqual(result.Body, png) {
					t.Fatal("raster response did not preserve PNG bytes and MIME type")
				}
			} else if len(result.Body) != 0 {
				t.Fatal("unavailable avatar returned upstream data")
			}
		})
	}
}

func TestAvatarProjectionUsesExactIdentifiers(t *testing.T) {
	users, ok := agentUsers(map[string]any{"data": map[string]any{
		"viewer": map[string]any{"emby_id": json.Number("9007199254740993"), "avatar_version": json.Number("0012")},
		"other":  map[string]any{"emby_id": "../viewer", "avatar_version": "https://example.invalid/image"},
	}})
	if !ok || len(users.Users) != 2 {
		t.Fatalf("missing projected users: %#v", users)
	}
	if other, viewer := users.Users[0], users.Users[1]; other["emby_id"] != nil || other["avatar_version"] != nil ||
		viewer["emby_id"] != "9007199254740993" || viewer["avatar_version"] != "12" {
		t.Fatalf("incorrect avatar projection: %#v", users.Users)
	}
	if row := agentSession(map[string]any{"user_id": "viewer", "avatar_version": json.Number("17")}); row["avatar_version"] != "17" {
		t.Fatalf("missing session avatar version: %#v", row)
	}
}
