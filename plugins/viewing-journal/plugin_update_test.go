package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

func TestPluginVersionComparison(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        int
	}{
		{"0.2.26", "0.2.25", 1},
		{"1.0.0", "0.99.99", 1},
		{"0.2.25", "0.2.25", 0},
		{"0.2.24", "0.2.25", -1},
	} {
		if got := comparePluginVersions(test.left, test.right); got != test.want {
			t.Fatalf("comparePluginVersions(%q, %q) = %d, want %d", test.left, test.right, got, test.want)
		}
	}
	for _, version := range []string{"0.2.25", "12.3.0"} {
		if !validPluginVersion(version) {
			t.Fatalf("valid version rejected: %s", version)
		}
	}
	for _, version := range []string{"", "v0.2.25", "0.2", "0.2.25-beta", "0.2.x"} {
		if validPluginVersion(version) {
			t.Fatalf("invalid version accepted: %s", version)
		}
	}
}

func TestFetchPluginReleaseRequiresInstallablePackage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Accept") != "application/vnd.github+json" ||
			r.Header.Get("User-Agent") == "" {
			t.Errorf("unexpected release request: %#v", r)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"reelfootprint-v0.2.26","html_url":"https://github.com/484198xx/novaemby-reelfootprint/releases/tag/reelfootprint-v0.2.26","assets":[{"name":"reelfootprint-0.2.26.zip"}]}`))
	}))
	defer server.Close()

	release, err := fetchPluginRelease(context.Background(), server.Client(), server.URL)
	if err != nil || release.version != "0.2.26" || release.url == "" {
		t.Fatalf("release was not parsed: %#v, %v", release, err)
	}
	if status := makePluginUpdateStatus("0.2.25", release, true); !status.UpdateAvailable ||
		status.LatestVersion != "0.2.26" || status.ReleaseURL != release.url {
		t.Fatalf("new release was not reported: %#v", status)
	}
	if status := makePluginUpdateStatus("0.2.26", release, true); status.UpdateAvailable {
		t.Fatalf("same release was reported as an update: %#v", status)
	}
	if status := makePluginUpdateStatus("0.2.27", release, true); status.UpdateAvailable {
		t.Fatalf("older release was reported as an update: %#v", status)
	}
}

func TestFetchPluginReleaseRejectsMissingPackageAndUntrustedURL(t *testing.T) {
	for _, body := range []string{
		`{"tag_name":"reelfootprint-v0.2.26","html_url":"https://github.com/484198xx/novaemby-reelfootprint/releases/tag/reelfootprint-v0.2.26","assets":[]}`,
		`{"tag_name":"reelfootprint-v0.2.26","html_url":"https://example.com/releases/26","assets":[{"name":"reelfootprint-0.2.26.zip"}]}`,
		`{"tag_name":"other-v0.2.26","html_url":"https://github.com/484198xx/novaemby-reelfootprint/releases/tag/other","assets":[{"name":"reelfootprint-0.2.26.zip"}]}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))
		_, err := fetchPluginRelease(context.Background(), server.Client(), server.URL)
		server.Close()
		if err == nil {
			t.Fatalf("uninstallable or untrusted release was accepted: %s", body)
		}
	}
}

func TestPluginReleaseCheckerCachesLatestRelease(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"reelfootprint-v0.2.26","html_url":"https://github.com/484198xx/novaemby-reelfootprint/releases/tag/reelfootprint-v0.2.26","assets":[{"name":"reelfootprint-0.2.26.zip"}]}`))
	}))
	defer server.Close()
	checker := pluginReleaseChecker{apiURL: server.URL, client: server.Client()}
	for range 2 {
		release, checked := checker.latest(context.Background())
		if !checked || release.version != "0.2.26" {
			t.Fatalf("release check failed: %#v, %v", release, checked)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("release check made %d requests, want 1", calls.Load())
	}
}

func TestPluginUpdateRouteReturnsCurrentVersionWhenReleaseCheckFails(t *testing.T) {
	app := &application{}
	response := app.updateCheck(nil, &sdk.Request{})
	if response.Status != http.StatusOK {
		t.Fatalf("update check returned status %d", response.Status)
	}
	var result pluginUpdateStatus
	if err := json.Unmarshal(response.Body, &result); err != nil {
		t.Fatal(err)
	}
	if result.UpdateAvailable || result.Checked || result.CurrentVersion != "" {
		t.Fatalf("invalid host version should not offer an update: %#v", result)
	}
}
