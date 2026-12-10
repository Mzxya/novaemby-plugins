package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

type adminSession struct {
	client *http.Client
	mu     sync.Mutex
	config nextEmbyConfig
	jar    http.CookieJar
	retry  time.Time
}

var errAdminLogin = errors.New("无法登录 NextEmby 管理员后台，请检查地址、用户名和密码")

func newAdminSession(client *http.Client) *adminSession {
	connection := *client
	connection.Jar = nil
	connection.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &adminSession{client: &connection}
}

func (s *adminSession) do(request *http.Request, config nextEmbyConfig) (*http.Response, error) {
	base, err := url.Parse(config.base)
	if err != nil || request.URL.User != nil ||
		request.URL.Scheme != base.Scheme || request.URL.Host != base.Host ||
		request.Host != base.Host ||
		!strings.HasPrefix(request.URL.Path, strings.TrimRight(base.Path, "/")+"/api/") {
		return nil, errors.New("NextEmby 管理员请求超出已配置的地址")
	}
	send := func(jar http.CookieJar) (*http.Response, error) {
		out := request.Clone(request.Context())
		out.Header.Del("Authorization")
		out.Header.Del("Cookie")
		if out.Method == http.MethodPost {
			out.Header.Set("Origin", base.Scheme+"://"+base.Host)
		}
		connection := *s.client
		connection.Jar = jar
		return connection.Do(out)
	}
	jar, err := s.authenticate(request.Context(), config, request.URL)
	if err != nil {
		return nil, err
	}
	response, err := send(jar)
	if err != nil || !adminSessionExpired(response) {
		return response, err
	}
	s.invalidate(jar)
	if request.Method != http.MethodGet {
		return response, nil
	}
	response.Body.Close()
	jar, err = s.authenticate(request.Context(), config, request.URL)
	if err != nil {
		return nil, err
	}
	response, err = send(jar)
	if err == nil && adminSessionExpired(response) {
		response.Body.Close()
		s.mu.Lock()
		if s.jar == jar {
			s.jar = nil
			s.retry = time.Now().Add(20 * time.Second)
		}
		s.mu.Unlock()
		return nil, errAdminLogin
	}
	return response, err
}

func adminSessionExpired(response *http.Response) bool {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	case http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect:
		location, err := response.Location()
		return err == nil && strings.HasSuffix(strings.TrimRight(location.Path, "/"), "/login")
	default:
		return false
	}
}

func (s *adminSession) invalidate(jar http.CookieJar) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jar == jar {
		s.jar = nil
	}
}

func (s *adminSession) authenticate(ctx context.Context, config nextEmbyConfig, endpoint *url.URL) (http.CookieJar, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if s.config != config {
		s.config, s.jar, s.retry = config, nil, time.Time{}
	}
	if s.jar != nil && len(s.jar.Cookies(endpoint)) > 0 {
		return s.jar, nil
	}
	if time.Now().Before(s.retry) {
		return nil, errAdminLogin
	}
	jar, err := s.login(ctx, config, endpoint)
	if err != nil {
		if ctx.Err() == nil {
			s.retry = time.Now().Add(20 * time.Second)
		}
		return nil, err
	}
	s.jar, s.retry = jar, time.Time{}
	return jar, nil
}

func (s *adminSession) login(parent context.Context, config nextEmbyConfig, endpoint *url.URL) (http.CookieJar, error) {
	if !config.hasAdmin() {
		return nil, errAdminLogin
	}
	loginURL, err := url.JoinPath(config.base, "api/admin/login")
	if err != nil {
		return nil, errAdminLogin
	}
	body, err := json.Marshal(map[string]string{"username": config.adminUsername, "password": config.adminPassword})
	if err != nil {
		return nil, errAdminLogin
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	login, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, bytes.NewReader(body))
	if err != nil {
		return nil, errAdminLogin
	}
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Accept", "application/json")
	login.Header.Set("Origin", login.URL.Scheme+"://"+login.URL.Host)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, errAdminLogin
	}
	connection := *s.client
	connection.Jar = jar
	response, err := connection.Do(login)
	if err != nil {
		return nil, errAdminLogin
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices || len(jar.Cookies(endpoint)) == 0 {
		return nil, errAdminLogin
	}
	const maxLoginResponse = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxLoginResponse+1))
	if err != nil || len(raw) > maxLoginResponse {
		return nil, errAdminLogin
	}
	document, err := parseAgentJSON(raw)
	if err != nil || rejectedByAgent(document) {
		return nil, errAdminLogin
	}
	if _, ok := document.(map[string]any); !ok {
		return nil, errAdminLogin
	}
	return jar, nil
}
