package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

type nextEmbyConfig struct {
	base          string
	endpoint      string
	token         string
	adminUsername string
	adminPassword string
}

func (config nextEmbyConfig) hasAdmin() bool {
	return config.adminUsername != "" && config.adminPassword != ""
}

func (config nextEmbyConfig) secrets() []string {
	return []string{config.token, config.adminPassword}
}

func readNextEmbyConfig(config sdk.Config) (nextEmbyConfig, error) {
	base := strings.TrimSpace(config.String("nextEmbyURL"))
	token := strings.TrimSpace(config.String("nextEmbyToken"))
	username := strings.TrimSpace(config.String("nextEmbyAdminUsername"))
	password := config.String("nextEmbyAdminPassword")
	if base == "" && token == "" && username == "" && password == "" {
		return nextEmbyConfig{}, nil
	}
	if (username == "") != (password == "") {
		return nextEmbyConfig{}, errors.New("请同时填写 NextEmby 管理员用户名和密码")
	}
	if base == "" || username == "" && token == "" {
		return nextEmbyConfig{}, errors.New("请填写 NextEmby 服务地址和管理员账号，或清空 NextEmby 配置")
	}
	address, err := url.Parse(base)
	if err != nil || address.Hostname() == "" ||
		address.Scheme != "http" && address.Scheme != "https" ||
		address.User != nil || address.RawQuery != "" || address.ForceQuery ||
		strings.Contains(base, "#") || strings.ContainsAny(base, "\\\r\n\t") {
		return nextEmbyConfig{}, errors.New("NextEmby 地址需要使用不带凭据、查询参数或片段的 HTTP(S) 根地址")
	}
	if strings.IndexFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return nextEmbyConfig{}, errors.New("NextEmby Agent Key 不能包含空白或控制字符")
	}
	return nextEmbyConfig{
		base: address.String(), endpoint: address.JoinPath("api", "active_sessions").String(), token: token,
		adminUsername: username, adminPassword: password,
	}, nil
}

func nextEmbyConfigured(host *sdk.Host) bool {
	if host == nil {
		return false
	}
	config, err := readNextEmbyConfig(host.Config())
	return err == nil && config.endpoint != ""
}

func newNextEmbyClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{
		Transport: transport,
		Timeout:   4 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type nextEmbySession struct {
	SessionID  identifier      `json:"session_id"`
	ItemID     identifier      `json:"item_id"`
	UserID     identifier      `json:"user_id"`
	UserName   string          `json:"user_name"`
	DeviceName string          `json:"device_name"`
	ClientName string          `json:"client_name"`
	Client     string          `json:"client"`
	Location   string          `json:"location"`
	Virtual    bool            `json:"is_virtual"`
	Download   bool            `json:"is_download"`
	SourceTag  json.RawMessage `json:"source_tag"`
	Mode       json.RawMessage `json:"playback_mode"`
	AppVersion json.RawMessage `json:"app_version"`
	Bitrate    json.RawMessage `json:"bitrate_mbps"`
	Limit      json.RawMessage `json:"allocated_limit_mbps"`
	Speed      json.RawMessage `json:"speed"`
	MediaInfo  json.RawMessage `json:"media_info"`
}

type nextEmbyRequest func(*http.Request) (*http.Response, error)

func loadNextEmbySessions(ctx context.Context, do nextEmbyRequest, config nextEmbyConfig) ([]nextEmbySession, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, config.endpoint, nil)
	if err != nil {
		return nil, errors.New("无法创建 NextEmby 会话查询")
	}
	request.Header.Set("Accept", "application/json")
	if !config.hasAdmin() {
		request.Header.Set("Authorization", "Bearer "+config.token)
	}
	response, err := do(request)
	if err != nil {
		return nil, errors.New("NextEmby 会话查询失败")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("NextEmby 会话查询未成功")
	}
	const bodyLimit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, bodyLimit+1))
	if err != nil || len(body) > bodyLimit {
		return nil, errors.New("NextEmby 会话响应无法读取")
	}
	var sessions []nextEmbySession
	if err := json.Unmarshal(body, &sessions); err != nil || len(sessions) > 4096 {
		return nil, errors.New("NextEmby 会话响应格式无效")
	}
	return sessions, nil
}

type nextEmbyTarget struct {
	id, session, item, userID, userName, device, client string
}

func (remote nextEmbySession) forItem(target nextEmbyTarget) bool {
	return !remote.Download && target.item != "" && target.item == remote.ItemID.String()
}

func (remote nextEmbySession) synthetic() bool {
	return remote.Virtual || strings.HasPrefix(remote.SessionID.String(), "virtual_")
}

func (remote nextEmbySession) clientAgrees(target nextEmbyTarget) bool {
	client := strings.TrimSpace(remote.ClientName)
	if client == "" {
		client = strings.TrimSpace(remote.Client)
	}
	local := strings.TrimSpace(target.client)
	return client == "" || local == "" || strings.EqualFold(client, local)
}

func (remote nextEmbySession) accountAgrees(target nextEmbyTarget, requireEvidence bool) bool {
	if target.userName != "" && remote.UserName != "" {
		return target.userName == remote.UserName
	}
	if target.userID != "" && remote.UserID != "" {
		return target.userID == remote.UserID.String()
	}
	return !requireEvidence
}

func (remote nextEmbySession) city() string {
	location := strings.TrimSpace(remote.Location)
	if len(location) > 160 || strings.IndexFunc(location, unicode.IsControl) >= 0 {
		return ""
	}
	// The location field can be absent or filled with a literal address by
	// some providers. Keep only a location label, not an IP or endpoint.
	parts := strings.FieldsFunc(location, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("[]()<>;,/|，；（）【】", r)
	})
	for _, part := range parts {
		part = strings.Trim(part, ".")
		if _, err := netip.ParseAddr(part); err == nil {
			return ""
		}
		if _, err := netip.ParseAddrPort(part); err == nil {
			return ""
		}
	}
	return location
}

type nextEmbyPlayback struct {
	BitrateMbps float64 `json:"bitrateMbps,omitempty"`
	LimitMbps   float64 `json:"limitMbps,omitempty"`
	Speed       string  `json:"speed,omitempty"`
	Source      string  `json:"source,omitempty"`
	Mode        string  `json:"mode,omitempty"`
	AppVersion  string  `json:"appVersion,omitempty"`
}

type nextEmbyObservation struct {
	city     string
	playback nextEmbyPlayback
}

func (remote nextEmbySession) observation() nextEmbyObservation {
	playback := nextEmbyPlayback{
		BitrateMbps: nextEmbyMbps(remote.Bitrate),
		LimitMbps:   nextEmbyMbps(remote.Limit),
		Speed:       nextEmbySpeed(remote.Speed),
		AppVersion:  nextEmbyAppVersion(nextEmbyText(remote.AppVersion)),
	}
	if playback.BitrateMbps == 0 && len(remote.MediaInfo) > 0 {
		var media struct {
			Bitrate json.RawMessage `json:"bitrate_mbps"`
		}
		if json.Unmarshal(remote.MediaInfo, &media) == nil {
			playback.BitrateMbps = nextEmbyMbps(media.Bitrate)
		}
	}
	switch tag := nextEmbyText(remote.SourceTag); tag {
	case "SHA1", "O2P", "P2P", "ORID", "EMBY", "SHARE", "ED2K", "SHIELD":
		playback.Source = tag
	}
	if nextEmbyText(remote.Mode) == "omni" {
		playback.Mode = "omni"
	}
	return nextEmbyObservation{city: remote.city(), playback: playback}
}

func nextEmbyText(raw json.RawMessage) string {
	if len(raw) == 0 || len(raw) > 512 {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func nextEmbyMbps(raw json.RawMessage) float64 {
	// Read each optional rate separately so a malformed / unavailable field
	// does not discard the accompanying session identity or location.
	if len(raw) == 0 || len(raw) > 64 {
		return 0
	}
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, "\"") {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0
		}
		text = strings.TrimSpace(value)
	}
	if len(text) > 32 || !json.Valid([]byte(text)) {
		return 0
	}
	rate, err := strconv.ParseFloat(text, 64)
	const maxMbps = 1_000_000
	if err != nil || !(rate > 0 && rate <= maxMbps) {
		return 0
	}
	return rate
}

func nextEmbySpeed(raw json.RawMessage) string {
	if len(raw) == 0 || len(raw) > 96 {
		return ""
	}
	value := strings.TrimSpace(string(raw))
	if strings.HasPrefix(value, "\"") {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return ""
		}
		value = strings.TrimSpace(text)
	} else if !json.Valid([]byte(value)) {
		return ""
	}
	if value == "" || len(value) > 64 {
		return ""
	}
	units := []string{"GiB/s", "MiB/s", "KiB/s", "GB/s", "MB/s", "KB/s", "Gbps", "Mbps", "Kbps", "Mbit/s", "Kbit/s", "Gbit/s", "B/s", "bps", "倍", "x"}
	numeric := value
	unit := ""
	for _, candidate := range units {
		if strings.HasSuffix(strings.ToLower(value), strings.ToLower(candidate)) {
			numeric = strings.TrimSpace(value[:len(value)-len(candidate)])
			unit = value[len(value)-len(candidate):]
			break
		}
	}
	rate, err := strconv.ParseFloat(numeric, 64)
	if err != nil || !(rate >= 0 && rate <= 1e12) {
		return ""
	}
	formatted := strconv.FormatFloat(rate, 'f', -1, 64)
	if unit != "" && unit != "x" && unit != "倍" {
		formatted += " "
	}
	return formatted + unit
}

func nextEmbyAppVersion(value string) string {
	if len(value) == 0 || len(value) > 80 || !strings.ContainsFunc(value, unicode.IsDigit) ||
		strings.IndexFunc(value, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" .-+_()", r)
		}) >= 0 {
		return ""
	}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == '(' || r == ')' }) {
		if _, err := netip.ParseAddr(part); err == nil {
			return ""
		}
	}
	return value
}

// Reserve exact item/session identities first. Only a reciprocal unique match
// can assign an observation, including when another candidate has none.
func matchNextEmby(targets []nextEmbyTarget, sessions []nextEmbySession) map[string]nextEmbyObservation {
	observations := make(map[string]nextEmbyObservation)
	knownTarget := make([]bool, len(targets))
	knownRemote := make([]bool, len(sessions))
	collectNextEmbyMatches(targets, sessions, observations, func(i, j int) bool {
		target, remote := targets[i], sessions[j]
		if !remote.forItem(target) || remote.synthetic() || target.session == "" || target.session != remote.SessionID.String() {
			return false
		}
		knownTarget[i], knownRemote[j] = true, true
		return remote.accountAgrees(target, false) && remote.clientAgrees(target) &&
			(target.device == "" || remote.DeviceName == "" || target.device == remote.DeviceName)
	})
	collectNextEmbyMatches(targets, sessions, observations, func(i, j int) bool {
		target, remote := targets[i], sessions[j]
		return !knownTarget[i] && !knownRemote[j] && remote.forItem(target) &&
			target.device != "" && target.device == remote.DeviceName &&
			remote.accountAgrees(target, true) && remote.clientAgrees(target)
	})
	return observations
}

func collectNextEmbyMatches(targets []nextEmbyTarget, sessions []nextEmbySession, observations map[string]nextEmbyObservation, matches func(i, j int) bool) {
	type candidate struct{ count, index int }
	byTarget := make([]candidate, len(targets))
	remoteCounts := make([]int, len(sessions))
	for i := range targets {
		for j := range sessions {
			if matches(i, j) {
				byTarget[i].count++
				byTarget[i].index = j
				remoteCounts[j]++
			}
		}
	}
	for i, match := range byTarget {
		if match.count == 1 && remoteCounts[match.index] == 1 {
			if observed := sessions[match.index].observation(); observed != (nextEmbyObservation{}) {
				observations[targets[i].id] = observed
			}
		}
	}
}

func (run *journalRuntime) pollNextEmby(ctx context.Context, host *sdk.Host) {
	defer run.workers.Done()
	client := newNextEmbyClient()
	defer client.CloseIdleConnections()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-run.nextEmbyUpdate:
		case <-ticker.C:
		}
		config, err := readNextEmbyConfig(host.Config())
		if err != nil || config.endpoint == "" || ctx.Err() != nil {
			continue
		}
		targets := run.history.activePlaybacks(time.Now())
		if len(targets) == 0 {
			continue
		}
		requestCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		do := client.Do
		if config.hasAdmin() {
			do = func(request *http.Request) (*http.Response, error) { return run.adminSession.do(request, config) }
		}
		sessions, err := loadNextEmbySessions(requestCtx, do, config)
		cancel()
		if err != nil {
			continue
		}
		current, err := readNextEmbyConfig(host.Config())
		if err != nil || current != config {
			continue
		}
		// Include sessions started during the request when deciding ambiguity.
		// Only a record originally eligible for this poll can receive its data.
		now := time.Now()
		eligible := make(map[string]int, len(targets))
		for i, target := range targets {
			eligible[target.id] = i
		}
		currentTargets := run.history.activePlaybacks(now)
		for _, target := range currentTargets {
			if index, found := eligible[target.id]; found {
				targets[index] = target
			} else {
				targets = append(targets, target)
			}
		}
		for id, observed := range matchNextEmby(targets, sessions) {
			if _, found := eligible[id]; found {
				run.history.captureNextEmby(id, observed, now)
			}
		}
	}
}
