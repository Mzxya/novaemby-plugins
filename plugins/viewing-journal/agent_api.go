package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

type agentRule func(any) bool

type agentField struct {
	rule     agentRule
	optional bool
}

type agentSchema map[string]agentField

func (schema agentSchema) accepts(value any) bool {
	fields, ok := value.(map[string]any)
	if !ok || len(fields) > len(schema) {
		return false
	}
	for name, input := range fields {
		field, known := schema[name]
		if !known || !field.rule(input) {
			return false
		}
	}
	for name, field := range schema {
		if _, present := fields[name]; !present && !field.optional {
			return false
		}
	}
	return true
}

func agentList(accept agentRule) agentRule {
	return func(value any) bool {
		rows, ok := value.([]any)
		if !ok || len(rows) == 0 {
			return false
		}
		for _, row := range rows {
			if !accept(row) {
				return false
			}
		}
		return true
	}
}

func agentText(value any) bool {
	_, ok := value.(string)
	return ok
}

func agentNonEmpty(value any) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}

func agentBoolean(value any) bool {
	_, ok := value.(bool)
	return ok
}

func agentSystemSettings(value any) bool {
	fields, ok := value.(map[string]any)
	if !ok {
		return false
	}
	if len(fields) == 1 {
		return agentBoolean(fields["enable_ip_lock"]) || agentBoolean(fields["disable_web_access"])
	}
	return len(fields) == 4 &&
		agentBoolean(fields["fallback_on_fail"]) &&
		agentBoolean(fields["fallback_for_guest"]) &&
		agentBoolean(fields["fallback_small_file"]) &&
		agentNonnegativeNumber(fields["fallback_small_file_size"])
}

func agentDate(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	_, err := time.Parse(dateLayout, text)
	return err == nil
}

func agentNonnegativeInt(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	n, err := number.Int64()
	return err == nil && n >= 0 && n <= math.MaxInt32
}

func agentNonnegativeNumber(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	n, err := number.Float64()
	return err == nil && n >= 0 && !math.IsInf(n, 0)
}

func agentSessionID(value any) bool {
	id, ok := value.(string)
	return ok && id == strings.TrimSpace(id) && id != "" && id != "." && id != ".." &&
		len(id) <= 256 && !strings.ContainsAny(id, "/\\") && strings.IndexFunc(id, unicode.IsControl) < 0
}

type agentOperation struct {
	method  string
	path    string
	schema  agentSchema
	message string
}

var agentOperations = map[string]agentOperation{
	"sys-stats":       {method: http.MethodGet, path: "api/sys_stats"},
	"active-sessions": {method: http.MethodGet, path: "api/active_sessions"},
	"users-list":      {method: http.MethodGet, path: "api/users/list"},
	"cache":           {method: http.MethodGet, path: "api/cache/list"},
	"users-create": {method: http.MethodPost, path: "api/users", message: "NextEmby 已接受新增用户请求", schema: agentSchema{
		"user":        {rule: agentNonEmpty},
		"password":    {rule: agentNonEmpty},
		"cookies":     {rule: agentText, optional: true},
		"expiry_date": {rule: agentDate, optional: true},
	}},
	"user-settings": {method: http.MethodPost, path: "api/user/update_settings", message: "NextEmby 已接受用户设置更新", schema: agentSchema{
		"cookies":    {rule: agentText, optional: true},
		"cache_path": {rule: agentText, optional: true},
	}},
	"user-remark": {method: http.MethodPost, path: "api/users/remark", message: "用户备注已更新", schema: agentSchema{
		"username": {rule: agentNonEmpty},
		"remark":   {rule: agentText},
	}},
	"user-edit": {method: http.MethodPost, path: "api/user/edit_info", message: "NextEmby 已接受账号信息更新", schema: agentSchema{
		"username": {rule: agentNonEmpty},
		"password": {rule: func(value any) bool { return value == nil || agentText(value) }, optional: true},
	}},
	"user-expiry": {method: http.MethodPost, path: "api/users/batch_expiry", message: "用户到期时间已更新", schema: agentSchema{
		"users": {rule: agentList(agentSchema{
			"username":    {rule: agentNonEmpty},
			"expiry_date": {rule: agentDate},
		}.accepts)},
	}},
	"user-ban": {method: http.MethodPost, path: "api/users/ban", message: "用户封禁状态已更新", schema: agentSchema{
		"username":  {rule: agentNonEmpty},
		"is_banned": {rule: agentBoolean},
	}},
	"user-delete": {method: http.MethodPost, path: "api/users/batch_delete", message: "NextEmby 已处理用户删除请求", schema: agentSchema{
		"usernames": {rule: agentList(agentNonEmpty)},
		"sync_emby": {rule: agentBoolean},
	}},
	"user-approve": {method: http.MethodPost, path: "api/users/batch_approve", message: "NextEmby 已处理注册审批请求", schema: agentSchema{
		"users": {rule: agentList(agentSchema{
			"user":    {rule: agentNonEmpty},
			"cookies": {rule: agentText, optional: true},
		}.accepts)},
	}},
	"admin-password": {method: http.MethodPost, path: "api/admin/reset_password", message: "NextEmby 已接受管理员密码重置请求", schema: agentSchema{
		"username":    {rule: agentNonEmpty},
		"old_cookies": {rule: agentNonEmpty},
		"password":    {rule: agentNonEmpty},
	}},
	"master-cookie": {method: http.MethodPost, path: "api/config/update_master_cookie", message: "NextEmby 已接受主账号 Cookie 更新", schema: agentSchema{
		"cookie": {rule: agentNonEmpty},
	}},
	"drive-check": {method: http.MethodPost, path: "api/system/check_admin_drive", message: "网盘健康检查已完成", schema: agentSchema{
		"force": {rule: agentBoolean},
	}},
	"user-group": {method: http.MethodPost, path: "api/system/update_user_group", message: "NextEmby 已接受用户组设置更新", schema: agentSchema{
		"overclock_mode": {rule: agentBoolean},
		"expire_days":    {rule: agentNonnegativeInt},
	}},
	"session-kill": {method: http.MethodPost, path: "api/session/kill", message: "NextEmby 已接受结束会话请求", schema: agentSchema{
		"session_id": {rule: agentSessionID},
	}},
	"notification-test": {method: http.MethodPost, path: "api/notification/test", message: "NextEmby 已接受通知测试请求", schema: agentSchema{
		"proxy_url": {rule: agentText},
	}},
	"system-settings": {method: http.MethodPost, path: "api/system/settings", message: "NextEmby 已接受系统设置更新", schema: agentSchema{
		"system": {rule: agentSystemSettings},
	}},
	"restart": {method: http.MethodPost, path: "api/restart", message: "NextEmby 已接受重启请求", schema: agentSchema{}},
}

func parseAgentJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected one JSON document")
	}
	return document, nil
}

type agentResponse struct {
	Data    any    `json:"data"`
	Message string `json:"message,omitempty"`
}

func (app *application) agentAPI(host *sdk.Host, request *sdk.Request) *sdk.Response {
	name := request.Params["operation"]
	if name == "status" {
		if request.Method != http.MethodGet {
			return agentMethodNotAllowed(http.MethodGet)
		}
		var config nextEmbyConfig
		if host != nil {
			config, _ = readNextEmbyConfig(host.Config())
		}
		return sdk.JSON(http.StatusOK, agentResponse{Data: map[string]bool{
			"configured": config.base != "", "adminConfigured": config.hasAdmin(), "agentConfigured": config.token != "",
		}})
	}
	operation, ok := agentOperations[name]
	if !ok {
		return failure(http.StatusNotFound, "此 NextEmby 操作不可用")
	}
	if request.Method != operation.method {
		return agentMethodNotAllowed(operation.method)
	}
	if host == nil {
		return failure(http.StatusServiceUnavailable, "请先配置 NextEmby 服务地址和管理员账号")
	}
	config, err := readNextEmbyConfig(host.Config())
	if err != nil || config.base == "" {
		return failure(http.StatusServiceUnavailable, "请先配置 NextEmby 服务地址和管理员账号")
	}
	run := app.state.Load()
	if run == nil {
		return failure(http.StatusServiceUnavailable, "观影足迹正在启动")
	}
	parent := request.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(run.context, cancel)
	defer stop()
	do := run.agentClient.Do
	if config.hasAdmin() {
		do = func(request *http.Request) (*http.Response, error) { return run.adminSession.do(request, config) }
	}
	return executeAgent(ctx, do, config, name, operation, request.Body)
}

func agentMethodNotAllowed(method string) *sdk.Response {
	response := failure(http.StatusMethodNotAllowed, "此操作不支持当前请求方法")
	response.Header.Set("Allow", method)
	return response
}

func executeAgent(ctx context.Context, do nextEmbyRequest, config nextEmbyConfig, name string, operation agentOperation, input []byte) *sdk.Response {
	path := operation.path
	var body io.Reader
	expectedCount := 0
	if operation.method == http.MethodPost {
		const maxAgentInput = 256 << 10
		if len(input) > maxAgentInput {
			return failure(http.StatusRequestEntityTooLarge, "提交的数据过大")
		}
		document, err := parseAgentJSON(input)
		if err != nil || !operation.schema.accepts(document) {
			return failure(http.StatusBadRequest, "提交的 NextEmby 参数不符合接口格式")
		}
		fields := document.(map[string]any)
		if name == "user-settings" && len(fields) == 0 {
			return failure(http.StatusBadRequest, "至少填写一项用户设置")
		}
		if name == "user-expiry" {
			expectedCount = len(fields["users"].([]any))
		}
		if name == "session-kill" {
			path += "/" + url.PathEscape(fields["session_id"].(string))
		} else {
			payload, err := json.Marshal(fields)
			if err != nil {
				return failure(http.StatusBadRequest, "提交的 NextEmby 参数无法编码")
			}
			body = bytes.NewReader(payload)
		}
	}
	endpoint, err := url.JoinPath(config.base, path)
	if err != nil {
		return failure(http.StatusServiceUnavailable, "NextEmby 地址配置无效")
	}
	request, err := http.NewRequestWithContext(ctx, operation.method, endpoint, body)
	if err != nil {
		return failure(http.StatusServiceUnavailable, "无法构建 NextEmby 请求")
	}
	request.Header.Set("Accept", "application/json")
	if config.hasAdmin() && name == "users-list" {
		request.URL.RawQuery = "page=1&pageSize=100"
	} else if !config.hasAdmin() {
		request.Header.Set("Authorization", "Bearer "+config.token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := do(request)
	if err != nil {
		if errors.Is(err, errAdminLogin) {
			return failure(http.StatusBadGateway, errAdminLogin.Error())
		}
		status := http.StatusBadGateway
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			status = http.StatusGatewayTimeout
		}
		if operation.method == http.MethodPost {
			return failure(status, "无法确认 NextEmby 操作结果，请先到 NextEmby 后台核对")
		}
		return failure(status, "无法连接 NextEmby，请检查服务地址和网络")
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		switch response.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			if config.hasAdmin() {
				return failure(http.StatusBadGateway, "NextEmby 未授权此操作，请检查管理员登录及该接口权限")
			}
			return failure(http.StatusBadGateway, "NextEmby 未授权此请求，请检查 Agent Key 和接口权限")
		case http.StatusTooManyRequests:
			return failure(http.StatusTooManyRequests, "NextEmby 正在限制请求频率，请稍后再试")
		default:
			return failure(http.StatusBadGateway, "NextEmby 返回 HTTP "+strconv.Itoa(response.StatusCode))
		}
	}
	const maxAgentResponse = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxAgentResponse+1))
	if err != nil || len(raw) > maxAgentResponse {
		return failure(http.StatusBadGateway, "无法读取 NextEmby 接口响应，请到 NextEmby 后台核对")
	}
	if operation.method == http.MethodPost && len(bytes.TrimSpace(raw)) == 0 {
		return agentMutationResult(name, operation.message, map[string]any{}, expectedCount)
	}
	document, err := parseAgentJSON(raw)
	if err != nil || rejectedByAgent(document) {
		return failure(http.StatusBadGateway, "NextEmby 接口未确认成功，请到 NextEmby 后台核对")
	}
	if operation.method == http.MethodPost {
		return agentMutationResult(name, operation.message, document, expectedCount)
	}
	projection, supported := projectAgentRead(name, document, config.secrets()...)
	if !supported {
		return failure(http.StatusBadGateway, "NextEmby 返回的数据格式与当前接口版本不一致")
	}
	if users, ok := projection.(agentUserList); ok && config.hasAdmin() {
		projection = readNextEmbyAdminUsers(ctx, do, config, request.URL, users)
	}
	return sdk.JSON(http.StatusOK, agentResponse{Data: projection})
}

func rejectedByAgent(document any) bool {
	fields, ok := document.(map[string]any)
	if !ok {
		return false
	}
	if success, present := fields["success"].(bool); present && !success {
		return true
	}
	switch status := fields["status"].(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(status)) {
		case "error", "fail", "failed", "failure":
			return true
		}
	case bool:
		if !status {
			return true
		}
	}
	switch err := fields["error"].(type) {
	case nil:
	case string:
		if strings.TrimSpace(err) != "" {
			return true
		}
	case bool:
		if err {
			return true
		}
	default:
		return true
	}
	if agentReportedSuccess(fields) {
		return false
	}
	switch detail := fields["detail"].(type) {
	case string:
		return strings.TrimSpace(detail) != ""
	case []any:
		return len(detail) > 0
	case map[string]any:
		return len(detail) > 0
	default:
		return false
	}
}

func agentReportedSuccess(fields map[string]any) bool {
	success, _ := fields["success"].(bool)
	status, _ := fields["status"].(string)
	statusOK, _ := fields["status"].(bool)
	return success || statusOK || strings.EqualFold(strings.TrimSpace(status), "success")
}

func agentMutationResult(name, message string, document any, expectedCount int) *sdk.Response {
	fields, ok := document.(map[string]any)
	if !ok {
		return failure(http.StatusBadGateway, "无法确认 NextEmby 操作结果，请先到 NextEmby 后台核对")
	}
	switch name {
	case "system-settings", "user-ban", "user-delete", "user-approve", "notification-test":
		if !agentReportedSuccess(fields) {
			return failure(http.StatusBadGateway, "NextEmby 未确认操作成功，请先到 NextEmby 后台核对")
		}
	}
	data := make(map[string]any)
	if count := fields["count"]; agentNonnegativeInt(count) {
		data["count"] = count
		if name == "user-expiry" {
			updated := count.(json.Number).String()
			message = "NextEmby 报告已更新 " + updated + " 个账号，本次提交 " + strconv.Itoa(expectedCount) + " 个"
		}
	}
	if valid, ok := fields["valid"].(bool); ok {
		data["valid"] = valid
		if !valid {
			switch name {
			case "users-create":
				message = "NextEmby 已接收新增用户请求，Cookie 未通过校验，请在后台核对账号"
			case "drive-check":
				message = "网盘健康检查已完成，未通过验证"
			default:
				message = "NextEmby 未通过参数校验，请在后台核对操作结果"
			}
		}
	}
	return sdk.JSON(http.StatusOK, agentResponse{Data: data, Message: message})
}
