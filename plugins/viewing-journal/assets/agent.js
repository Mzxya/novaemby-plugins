import { hydrateUserAvatars, nextEmbyAvatar } from "./identity.js";

const byId = id => document.getElementById(id);
const escape = value => String(value ?? "").replace(/[&<>"']/g, character => ({
  "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
})[character]);
const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });
const field = (key, label, type = "text", options = {}) => ({ key, label, type, required: true, ...options });
const optional = (definition, hint = "可选") => ({ ...definition, required: false, omitEmpty: true, hint });
const account = field("username", "用户名");
const password = field("password", "新密码", "secret", { password: true });
const expiry = field("expiry_date", "到期日", "date");
const cookies = field("cookies", "115 Cookie", "secret");
const toggle = (key, label, yes, no, value) => field(key, label, "boolean", { yes, no, value });

const operations = {
  "users-create": {
    title: "新增用户", fields: [field("user", "用户名"), password, optional(cookies), optional(expiry)],
    effect: "在 NextEmby 创建账号。",
  },
  "user-remark": {
    title: "修改备注", fields: [account, field("remark", "新备注", "textarea", { required: false, hint: "留空可清除备注。" })],
    target: true, effect: "保存所填用户的备注。",
  },
  "user-settings": {
    title: "当前身份 · Cookie 与缓存路径", fields: [optional(cookies, "填写新的 115 Cookie。"), optional(field("cache_path", "缓存路径"), "填写 NextEmby 中的完整缓存路径。")],
    identity: true, help: "此接口通过 NextEmby 当前认证身份定位账号。填写需要更新的项目。",
    effect: "更新当前接入身份的个人中心设置。",
  },
  "user-edit": {
    title: "当前身份 · 用户名与密码", fields: [field("username", "修改后的用户名"), optional(password, "填写后将修改登录密码。")],
    identity: true, help: "用户名是当前认证账号修改后的名称。修改后，请同步用于接入的登录凭据。",
    effect: "修改当前接入身份的用户名及已填写的密码。",
  },
  "user-expiry": {
    title: "批量修改到期日", batch: { key: "users", fields: [account, expiry], target: "username" },
    help: "此操作按当前接口示例提交用户名和到期日，并发上限只显示已有值。",
    effect: "按下列日期更新所选账号的到期日。",
  },
  "user-ban": {
    title: "封禁或解封", fields: [account, toggle("is_banned", "账号状态", "封禁", "解封")],
    target: true, danger: true, effect: "按下列选择更改该账号的访问权限。",
  },
  "user-delete": {
    title: "批量删除用户", fields: [field("usernames", "用户名", "lines", { hint: "每行一个用户名。" }),
      toggle("sync_emby", "同步到 Emby", "同步删除 Emby 账号", "仅删除 NextEmby 账号", false)],
    target: true, danger: true, effect: "永久删除列出的账号。请核对同步删除的范围。",
  },
  "user-approve": {
    title: "批量审批注册", batch: { key: "users", fields: [field("user", "待审批用户名"), optional(cookies)], target: "user" },
    effect: "批准列出的注册申请。已填写的 115 Cookie 随审批提交。",
  },
  "admin-password": {
    title: "重置管理员密码", fields: [field("username", "新管理员账号"), field("old_cookies", "安全验证 Cookie", "secret"), password],
    danger: true, effect: "更新 NextEmby 管理员账号和密码。保存后，请在 NovaEmby 插件设置中同步新凭据。",
  },
  "master-cookie": {
    title: "更换主账号 Cookie", fields: [field("cookie", "新的主账号 115 Cookie", "secret")],
    effect: "替换 NextEmby 主账号的 115 Cookie。",
  },
  "drive-check": {
    title: "检查管理员网盘", fields: [toggle("force", "检查方式", "强制重新检查", "普通检查", false)],
    effect: "检查当前管理员网盘的挂载状态。",
  },
  "user-group": {
    title: "更新用户组策略", fields: [toggle("overclock_mode", "秒传超频", "开启", "关闭"),
      field("expire_days", "到期账号保留天数", "number", { max: 2147483647, hint: "填 0 可关闭自动删除。" })],
    danger: true, effect: "同时更新秒传超频和到期账号自动删除策略。",
  },
  "session-kill": {
    title: "踢出播放会话", fields: [field("session_id", "会话 ID", "text", { maxLength: 256 })],
    danger: true, effect: "立即中断此会话的播放。",
  },
  "notification-test": {
    title: "发送测试通知", fields: [field("proxy_url", "通知代理地址", "secret", { required: false, hint: "没有代理地址时可留空。" })],
    effect: "向配置的通知渠道发送一条测试广播。",
  },
  restart: { title: "重启代理服务", danger: true, effect: "触发 NextEmby 代理重启，当前服务可能短暂中断。" },
};

const systemSettings = {
  enable_ip_lock: {
    title: "密码防护", result: "ipLockResult",
    effect: "更改 NextEmby 登录失败时的 IP 锁定策略。",
  },
  disable_web_access: {
    title: "浏览器访问媒体库", result: "webAccessResult", danger: true,
    effect: "更改用户通过浏览器访问 NextEmby 媒体库的权限。",
  },
  fallback: {
    title: "回源本地", result: "fallbackResult", wrap: "system",
    fields: [toggle("fallback_on_fail", "播放失败回源", "开启", "关闭"),
      toggle("fallback_for_guest", "无账号用户回源", "允许", "禁止"),
      toggle("fallback_small_file", "小文件回源", "开启", "关闭"),
      field("fallback_small_file_size", "小文件上限（MB）", "number", { decimal: true, hint: "填写用于判断小文件的大小阈值。" })],
    help: "请按 NextEmby 后台的现有配置填写本次要保留的设置。",
    effect: "同时保存三项回源开关和小文件阈值。",
  },
};

const page = {
  tab: "monitor", configured: null, adminConfigured: false, data: {}, selectedUsers: new Set(), read: null, writing: false, command: null,
};
const payloadFor = {
  monitor: ["sys-stats", "active-sessions"], users: ["users-list"], storage: ["cache"], system: [],
};
const modules = { "sys-stats": "metrics", "active-sessions": "sessions", "users-list": "users", cache: "cache" };
const monitorInterval = 10_000;
const dialog = byId("operationDialog");
const fields = byId("operationFields");
const form = byId("operationForm");
const operationBody = byId("operationBody");
const profile = byId("userDetailDialog");

function csrfToken() {
  const cookie = document.cookie.match(/(?:^|;\s*)nova_csrf=([^;]+)/)?.[1];
  if (!cookie) return "";
  try { return decodeURIComponent(cookie); } catch { return ""; }
}

async function api(operation, { signal, body } = {}) {
  const writing = body !== undefined;
  const headers = { Accept: "application/json" };
  if (writing) {
    const csrf = csrfToken();
    if (!csrf) throw new Error("缺少登录校验信息，请重新登录 NovaEmby 后重试。");
    headers["X-Nova-CSRF"] = csrf;
    headers["Content-Type"] = "application/json";
  }
  const timeout = AbortSignal.timeout(writing ? 25_000 : 14_000);
  const response = await fetch(new URL(`./agent-api/${operation}`, document.baseURI), {
    credentials: "same-origin", method: writing ? "POST" : "GET", headers,
    ...(writing && { body: JSON.stringify(body) }), signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  });
  if (response.status === 401) throw new Error("登录已失效，请重新登录 NovaEmby。");
  if (response.status === 403) throw new Error("当前账号没有此操作的权限，或登录校验已失效。");
  const result = await response.json().catch(() => null);
  if (!response.ok) {
    const reason = typeof result?.error === "string" ? result.error.trim().slice(0, 320) : "";
    throw new Error(reason || `NextEmby 请求失败（${response.status}）。`);
  }
  if (!result || typeof result !== "object" || !Object.hasOwn(result, "data")) throw new Error("收到无法读取的 NextEmby 响应。");
  return result;
}

function note(id, text) {
  const element = byId(id);
  element.hidden = !text;
  element.textContent = text;
}

function connection(configured, error = false, adminConfigured = false) {
  page.configured = configured;
  page.adminConfigured = adminConfigured;
  const view = byId("agentConnection");
  view.dataset.state = error ? "error" : configured ? "ready" : "idle";
  view.textContent = error ? "配置读取失败" : configured === null ? "正在读取配置" : configured
    ? (adminConfigured ? "管理员账号已配置" : "智能体接口已配置") : "尚未连接 NextEmby";
  byId("setupNotice").hidden = configured !== false;
  byId("identityScope").textContent = adminConfigured
    ? "当前通过插件配置中的管理员身份接入。此处操作交由 NextEmby 个人中心接口处理。"
    : "当前通过智能体密钥接入。操作账号由 NextEmby 的认证上下文确定。";
  setOperations();
}

function setOperations() {
  document.querySelectorAll("[data-operation]").forEach(button => { button.disabled = page.configured !== true || page.writing; });
}

function table(kind, heading, labels, body) {
  return `<table class="agent-table agent-table-${kind}" role="table" aria-labelledby="${heading}"><thead role="rowgroup"><tr role="row">${labels.map(label => `<th scope="col" role="columnheader">${escape(label)}</th>`).join("")}</tr></thead><tbody role="rowgroup">${body}</tbody></table>`;
}

const valueText = value => typeof value === "string" || typeof value === "number" ? String(value) : "";
const show = value => escape(valueText(value) || "—");
const rate = value => value !== null && value !== undefined && value !== "" && Number.isFinite(Number(value)) ? `${number.format(Number(value))} MB/s` : "—";
const percentage = value => value !== null && value !== undefined && value !== "" && Number.isFinite(Number(value)) ? `${number.format(Number(value))}%` : "—";
const mbps = value => value > 0 ? `${number.format(Number(value))} Mbps` : "";
const size = value => valueText(value) && Number.isFinite(Number(value)) ? number.format(Number(value)) : "—";

function cacheTime(value) {
  if (!valueText(value) || !Number.isFinite(Number(value))) return "—";
  const seconds = Math.max(0, Math.floor(Number(value)));
  const minutes = Math.floor(seconds / 60);
  return minutes ? `${number.format(minutes)} 分 ${seconds % 60} 秒` : `${seconds} 秒`;
}

function renderMetrics(data) {
  const memory = data.ram_physical_mb;
  const memoryUsage = memory > 0 ? `${number.format(memory >= 1024 ? memory / 1024 : memory)} ${memory >= 1024 ? "GB" : "MB"}` : "";
  const hasDisk = valueText(data.disk?.used) || valueText(data.disk?.total);
  const disk = hasDisk ? `${size(data.disk?.used)} / ${size(data.disk?.total)}` : "—";
  const metric = (label, value, caption = "") => `<div><dt>${label}</dt><dd><strong>${show(value)}</strong>${caption ? `<small>${escape(caption)}</small>` : ""}</dd></div>`;
  byId("agentMetrics").innerHTML = [metric("CPU", percentage(data.cpu)), metric("内存", percentage(data.ram), memoryUsage && `${memoryUsage} 物理内存`),
    metric("磁盘已用 / 总量", disk, hasDisk ? "GB" : ""), metric("整机下行", rate(data.net?.down)), metric("整机上行", rate(data.net?.up))].join("");
  return "";
}

const sessionSources = { ORID: "源盘直连", EMBY: "本地直通", SHARE: "分享链接", SHA1: "SHA1 校验命中", O2P: "源网盘秒传", P2P: "分布式秒传", ED2K: "云下载", SHIELD: "NextFind 顶替" };

function sessionProgress(session) {
  if (session.is_download) return "";
  const hint = session.is_hint_session || session.playback_hint_title;
  const position = hint ? session.playback_hint_position_ticks : session.position_ticks;
  const duration = hint ? session.playback_hint_duration_ticks : session.run_time_ticks;
  const reported = hint ? session.playback_hint_percentage : session.percentage;
  const value = reported ?? (Number.isFinite(position) && duration > 0 ? position * 100 / duration : null);
  if (!Number.isFinite(value)) return "";
  const percent = Math.round(Math.max(0, Math.min(100, value)));
  return `<small class="agent-session-progress"><progress max="100" value="${percent}" aria-label="观看进度 ${percent}%"></progress><span>${percent}%</span></small>`;
}

function renderSessions(sessions) {
  const rows = Array.isArray(sessions) ? sessions : [];
  const region = byId("agentSessions");
  byId("sessionCount").textContent = `NextEmby · ${number.format(rows.length)} 个会话`;
  region.innerHTML = rows.length ? table("sessions", "sessionsHeading", ["观看用户 / 媒体", "设备 / 客户端", "播放地 / 线路", "网络信息", "状态 / 进度", "操作"], rows.map(session => {
    const id = valueText(session.session_id);
    const userName = session.user_name || session.user_id || "未知用户";
    const client = [session.client_name || session.client, session.app_version].map(valueText).filter(Boolean).join(" · ");
    const title = session.playback_hint_title || session.item_name || session.item_id;
    const media = [...new Set([session.series_name, title, session.episode_title].filter(Boolean))].join(" · ");
    const status = session.is_download ? "下载中" : session.is_hint_session || session.playback_hint_title ? "播放提示"
      : session.is_paused === true ? "已暂停" : session.is_paused === false ? "播放中" : "活跃";
    const route = [session.playback_mode === "omni" ? "NextFind 超维" : "", sessionSources[session.source_tag]].filter(Boolean).join(" · ");
    const rates = [["码率", mbps(session.bitrate_mbps) || "未上报"], ["CDN 限速", mbps(session.allocated_limit_mbps)], ["速度", valueText(session.speed) || "未上报"]]
      .filter(([, value]) => value).map(([label, value]) => `<div><dt>${label}</dt><dd>${escape(value)}</dd></div>`).join("");
    return `<tr role="row"><td role="cell" data-label="观看用户 / 媒体"><span class="user-identity agent-user">${nextEmbyAvatar(userName, session.user_id, session.avatar_version)}<strong>${show(userName)}</strong></span><small class="agent-session-title" title="${escape(media)}">${show(media)}</small></td>
      <td role="cell" data-label="设备 / 客户端">${show(session.device_name)}${client ? `<small class="agent-session-title" title="${escape(client)}">${escape(client)}</small>` : ""}</td>
      <td role="cell" data-label="播放地 / 线路">${show(session.location)}${route ? `<small>${escape(route)}</small>` : ""}</td>
      <td role="cell" data-label="网络信息">${rates ? `<dl class="agent-session-rates">${rates}</dl>` : "—"}</td>
      <td role="cell" data-label="状态 / 进度"><span class="agent-session-status"${status === "播放中" ? " data-playing" : ""}>${status}</span>${sessionProgress(session)}
        ${session.is_over_limit ? '<small class="agent-danger">超限</small>' : ""}</td>
      <td role="cell" class="agent-col-action">${id ? `<button class="agent-text agent-danger" type="button" data-operation="session-kill" data-session="${escape(id)}" aria-label="踢出 ${escape(session.user_name || id)} 的会话">踢出会话</button>` : "—"}</td></tr>`;
  }).join("")) : "";
  hydrateUserAvatars(region);
  setOperations();
  return rows.length ? "" : "当前没有活跃会话。";
}

function users() { return page.data["users-list"]?.users || []; }

const accessState = user => user.is_banned ? "已封禁" : user.is_disabled ? "已停用" : user.is_expired ? "已到期" : user.is_banned === false ? "未封禁" : "";
const userSearchQuery = () => byId("agentUserSearch").value.trim().toLocaleLowerCase("zh-CN");
const matchesUser = (user, query) => !query || [user.username, user.remark].some(value => valueText(value).toLocaleLowerCase("zh-CN").includes(query));
const matchesUserStatus = user => {
  const key = { banned: "is_banned", disabled: "is_disabled", expired: "is_expired" }[byId("agentUserStatus").value];
  return !key || user[key] === true;
};
let savedRemark;

function renderUsers(data) {
  const query = userSearchQuery();
  const all = Array.isArray(data.users) ? data.users : [];
  const partial = data.total > all.length;
  const serverNames = new Set(all.map(user => user.username));
  if (!partial) {
    for (const username of page.selectedUsers) if (!serverNames.has(username)) page.selectedUsers.delete(username);
  }
  note("usersPartial", partial ? `已加载 ${number.format(all.length)} / ${number.format(data.total)} 个账号，搜索范围限于已加载的账号。可刷新重试。` : "");
  const shown = all.filter(user => matchesUser(user, query) && matchesUserStatus(user));
  const region = byId("agentUsers");
  const focused = region.contains(document.activeElement) ? document.activeElement : null;
  region.innerHTML = shown.length ? table("users", "usersHeading", ["选择", "用户名", "备注", "到期日", "并发", "访问状态", "操作"], shown.map(user => {
    const name = valueText(user.username);
    const saved = savedRemark?.username === name && savedRemark.remark === (user.remark || "");
    return `<tr role="row"><td role="cell" class="agent-col-check"><label class="agent-check"><input type="checkbox" data-username="${escape(name)}" aria-label="选择 ${escape(name)}"${page.selectedUsers.has(name) ? " checked" : ""}></label></td>
      <td role="cell" data-label="用户名"><span class="user-identity agent-user">${nextEmbyAvatar(name, user.emby_id, user.avatar_version)}<strong>${show(name)}</strong></span></td><td role="cell" data-label="备注" class="agent-user-remark"><span>${show(user.remark)}</span>${saved ? '<small class="agent-remark-saved">已保存</small>' : ""}</td>
      <td role="cell" data-label="到期日">${show(user.expiry_date)}</td><td role="cell" data-label="并发">${user.max_concurrent === undefined ? "—" : `${show(user.max_concurrent)} 台`}</td>
      <td role="cell" data-label="访问状态"><span class="agent-access"${user.is_banned || user.is_disabled || user.is_expired ? ' data-restricted' : ""}>${show(accessState(user))}</span></td>
      <td role="cell" class="agent-col-action"><div class="agent-user-actions">
        <button class="agent-text" type="button" data-operation="user-remark" data-username="${escape(name)}" aria-label="修改 ${escape(name)} 的备注">改备注</button>
        <button class="agent-text" type="button" data-user-detail="${escape(name)}" aria-label="查看 ${escape(name)} 的档案">查看档案</button>
      </div></td></tr>`;
  }).join("")) : "";
  hydrateUserAvatars(region);
  setOperations();
  if (focused) {
    const key = focused.hasAttribute("data-user-detail") ? "data-user-detail" : "data-username";
    const replacement = Array.from(region.querySelectorAll(`[${key}]`)).find(element =>
      element.tagName === focused.tagName && element.getAttribute(key) === focused.getAttribute(key));
    (replacement || byId("agentUserSearch")).focus({ preventScroll: true });
  }
  selectionStatus(shown.length, all.length);
  const showReceipt = savedRemark?.query === query && !shown.some(user => user.username === savedRemark.username);
  byId("remarkSavedNotice").classList.toggle("sr-only", !showReceipt);
  return shown.length ? "" : query || byId("agentUserStatus").value ? "没有找到匹配的用户。" : "用户清单为空。";
}

function showRemarkSaved(username, remark) {
  const query = userSearchQuery();
  const user = users().find(account => account.username === username);
  if (user) user.remark = remark;
  savedRemark = { username, remark, query };
  byId("remarkSavedNotice").textContent = `已保存「${username}」的备注。`;
  if (user && !matchesUser(user, query)) {
    note("usersNotice", renderUsers(page.data["users-list"]));
    return;
  }
  byId("remarkSavedNotice").classList.add("sr-only");
  const row = Array.from(byId("agentUsers").querySelectorAll('[data-operation="user-remark"]'))
    .find(button => button.dataset.username === username)?.closest("tr");
  const cell = row?.querySelector(".agent-user-remark");
  if (cell) {
    byId("agentUsers").querySelector(".agent-remark-saved")?.remove();
    cell.querySelector("span").textContent = remark || "—";
    const feedback = document.createElement("small");
    feedback.className = "agent-remark-saved";
    feedback.textContent = "已保存";
    cell.append(feedback);
  }
}

function userProfile(username) {
  const user = users().find(account => account.username === username);
  if (!user || profile.open) return;
  const stats = user.stats;
  const pairs = rows => rows.filter(([, value]) => valueText(value)).map(([label, value]) => `<div><dt>${label}</dt><dd>${show(value)}</dd></div>`).join("");
  const details = pairs([["用户名", user.username], ["备注", user.remark], ["注册日期", user.add_date], ["到期日", user.expiry_date],
    ["并发上限", user.max_concurrent === undefined ? "" : `${user.max_concurrent} 台`],
    ["用户模板", user.template], ["访问状态", accessState(user)], ["账号类型", user.is_temporary ? "临时账号" : ""], ["最近活动", stats?.last_active]]);
  const traffic = pairs([["近 24 小时", stats?.traf_1d_str], ["近 7 天", stats?.traf_7d_str], ["近 30 天", stats?.traf_30d_str]]);
  const totals = pairs([["近 24 小时记录数", stats?.count_24h], ["近 24 小时时长", stats?.dur_1d_str],
    ["近 30 天记录数", stats?.count_30d], ["近 30 天时长", stats?.dur_30d_str]]);
  const trafficNotice = page.data["users-list"]?.trafficAvailable === false;
  byId("userDetailTitle").innerHTML = `${nextEmbyAvatar(user.username, user.emby_id, user.avatar_version)}<span>${escape(user.username)}</span>`;
  byId("userDetailBody").innerHTML = `<dl class="agent-profile">${details}</dl>
    ${traffic || trafficNotice ? `<h3 class="agent-profile-heading">账号流量</h3>
      ${traffic ? `<dl class="agent-profile">${traffic}</dl>` : ""}
      ${trafficNotice ? '<p class="agent-empty">暂时无法读取管理员流量统计。</p>' : ""}` : ""}
    ${totals ? `<h3 class="agent-profile-heading">账号活动汇总</h3><dl class="agent-profile">${totals}</dl>` : ""}
    <div class="agent-profile-actions" role="group" aria-label="管理此账号">
      <button class="action" type="button" data-operation="user-expiry" data-username="${escape(username)}">修改到期日</button>
      <button class="action" type="button" data-operation="user-ban" data-username="${escape(username)}" data-banned="${user.is_banned === true}">${user.is_banned ? "解封账号" : "封禁账号"}</button>
      <button class="agent-text agent-danger" type="button" data-operation="user-delete" data-username="${escape(username)}">删除账号</button>
    </div>`;
  profile.showModal();
  hydrateUserAvatars(profile);
  setOperations();
  byId("userDetailBody").scrollTop = 0;
}

function selectionStatus(visible = byId("agentUsers").querySelectorAll("tbody tr").length, total = users().length) {
  const selected = page.selectedUsers.size;
  const visibleSelected = byId("agentUsers").querySelectorAll('input[data-username]:checked').length;
  const hidden = selected - visibleSelected;
  byId("userSelection").textContent = `显示 ${visible} / ${total} 人`;
  byId("userSelectionBar").hidden = !selected;
  byId("userSelectionScope").textContent = selected ? `已选 ${selected} 人${hidden ? `，其中 ${hidden} 人不在当前筛选结果` : ""}` : "";
  const selectVisible = byId("selectVisibleUsers");
  selectVisible.disabled = !visible;
  selectVisible.checked = visible > 0 && visibleSelected === visible;
  selectVisible.indeterminate = visibleSelected > 0 && visibleSelected < visible;
}

function renderCache(cache) {
  const rows = Array.isArray(cache) ? cache : [];
  byId("cacheCount").textContent = `${number.format(rows.length)} 条缓存`;
  byId("agentCache").innerHTML = rows.length ? table("cache", "cacheHeading", ["文件", "用户 / 网盘账号", "剩余有效期"], rows.map(item => `<tr role="row">
    <td role="cell" data-label="文件"><strong>${show(item.file_name)}</strong>${item.is_mismatch ? "<small>网盘账号不匹配</small>" : ""}</td>
    <td role="cell" data-label="用户 / 网盘账号">${show(item.user)}${item.provider_account_name ? `<small>${show(item.provider_account_name)}</small>` : ""}</td>
    <td role="cell" data-label="剩余有效期">${escape(cacheTime(item.expires_in))}</td></tr>`).join("")) : "";
  return rows.length ? "" : "当前没有缓存记录。";
}

const renderers = { "sys-stats": renderMetrics, "active-sessions": renderSessions, "users-list": renderUsers, cache: renderCache };

function readFailure(error) {
  if (error.name === "TimeoutError") return "读取超时，请刷新重试。";
  if (error instanceof TypeError) return "无法连接服务器，请刷新重试。";
  return error.message || "读取失败，请刷新重试。";
}

function showReadNotice(operation, message, failed = false) {
  const id = `${modules[operation]}Read`;
  const notice = byId(id);
  notice.toggleAttribute("data-failed", failed);
  if (notice.textContent !== message) note(id, message);
}

function showUpdated(operation) {
  const now = new Date();
  const stamp = byId(`${modules[operation]}Updated`);
  stamp.dateTime = now.toISOString();
  stamp.textContent = `上次成功更新 ${clock.format(now)}`;
  stamp.hidden = false;
}

function monitorReady() {
  return page.tab === "monitor" && document.visibilityState === "visible" && page.configured === true &&
    !page.writing && !dialog.open && !profile.open;
}

function canUpdateMonitor(operation) {
  return monitorReady() && (operation !== "active-sessions" ||
    !byId("sessionsSection").querySelector("button:focus-visible, button:active"));
}

function refreshMonitor() {
  if (!page.read && monitorReady()) reload({ background: true });
}

async function reload({ check = false, background = false } = {}) {
  page.read?.abort();
  const controller = page.read = new AbortController();
  const panel = byId(`${page.tab}Panel`);
  const wanted = background ? payloadFor[page.tab].filter(canUpdateMonitor) : payloadFor[page.tab];
  const button = byId("refresh");
  if (!background) {
    panel.setAttribute("aria-busy", "true");
    button.disabled = true;
    note("agentError", "");
  }
  try {
    if (check || page.configured === null) {
      try {
        const { data } = await api("status", { signal: controller.signal });
        if (controller.signal.aborted) return;
        connection(data?.configured === true, false, data?.adminConfigured === true);
      } catch (error) {
        if (controller.signal.aborted) return;
        connection(null, true);
        note("agentError", readFailure(error));
        return;
      }
    }
    if (!page.configured) {
      for (const operation of wanted) {
        const hasData = Object.hasOwn(page.data, operation);
        showReadNotice(operation, hasData ? "等待配置 NextEmby。当前显示上次读取结果。" : "等待配置 NextEmby。");
      }
      return;
    }
    await Promise.all(wanted.map(async operation => {
      const hasData = Object.hasOwn(page.data, operation);
      if (!hasData && !background) showReadNotice(operation, "正在读取…");
      try {
        const { data } = await api(operation, { signal: controller.signal });
        if (controller.signal.aborted || (background && !canUpdateMonitor(operation))) return;
        if (!background || !hasData || JSON.stringify(page.data[operation]) !== JSON.stringify(data)) {
          note(`${modules[operation]}Notice`, renderers[operation](data));
        }
        page.data[operation] = data;
        showReadNotice(operation, "");
        showUpdated(operation);
      } catch (error) {
        if (controller.signal.aborted || (background && !canUpdateMonitor(operation))) return;
        const reason = readFailure(error);
        showReadNotice(operation, hasData ? `${reason} 当前显示上次读取结果。` : reason, true);
      }
    }));
  } finally {
    if (page.read === controller || panel.hidden) panel.setAttribute("aria-busy", "false");
    if (page.read === controller) {
      page.read = null;
      button.disabled = false;
    }
  }
}

function activate(tab, focus = false) {
  page.tab = tab;
  for (const name of Object.keys(payloadFor)) {
    const selected = name === tab;
    const button = byId(`${name}Tab`);
    button.tabIndex = selected ? 0 : -1;
    button.setAttribute("aria-selected", String(selected));
    byId(`${name}Panel`).hidden = !selected;
    if (selected && focus) button.focus();
  }
  reload();
}

function fieldControl(definition, supplied) {
  const label = document.createElement("label");
  label.className = "agent-field";
  label.dataset.fieldType = definition.type;
  const caption = document.createElement("span");
  caption.textContent = definition.label;
  let control;
  if (definition.type === "boolean") {
    control = document.createElement("select");
    control.add(new Option("请选择", ""), undefined);
    control.add(new Option(definition.yes, "true"));
    control.add(new Option(definition.no, "false"));
  } else if (["textarea", "lines"].includes(definition.type)) {
    control = document.createElement("textarea");
    control.rows = 3;
  } else {
    control = document.createElement("input");
    control.type = definition.type === "secret" ? "password" : definition.type;
    if (definition.type === "number") {
      control.min = "0";
      control.step = definition.decimal ? "any" : "1";
      if (definition.max !== undefined) control.max = String(definition.max);
    }
    if (definition.maxLength) control.maxLength = definition.maxLength;
  }
  control.name = definition.key;
  control.required = definition.required;
  control.autocomplete = definition.password ? "new-password" : "off";
  control.value = supplied ?? definition.value ?? "";
  if (definition.type === "secret") { control.spellcheck = false; control.autocapitalize = "off"; }
  label.append(caption, control);
  if (definition.hint) {
    const hint = document.createElement("small");
    hint.textContent = definition.hint;
    label.append(hint);
  }
  return label;
}

function batchEditor(definition, selected) {
  const group = document.createElement("div");
  group.className = "agent-batch";
  const add = document.createElement("button");
  add.type = "button";
  add.className = "action";
  add.textContent = "添加一人";
  group.append(add);
  function sync() {
    const rows = Array.from(group.querySelectorAll("fieldset"));
    rows.forEach((row, index) => {
      row.querySelector("legend").textContent = `账号 ${index + 1}`;
      row.querySelector("button").hidden = rows.length === 1;
    });
  }
  function insert(name, focus = false) {
    const row = document.createElement("fieldset");
    row.className = "agent-batch-row";
    const caption = document.createElement("legend");
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "agent-text";
    remove.textContent = "移除此人";
    remove.onclick = () => { row.remove(); sync(); add.focus(); };
    row.append(caption, ...definition.fields.map(input => fieldControl(input, input.key === definition.target ? name : undefined)), remove);
    group.insertBefore(row, add);
    if (focus) { sync(); row.querySelector("input")?.focus(); }
  }
  add.onclick = () => insert("", true);
  for (const name of selected.length ? selected : [""]) insert(name);
  sync();
  return group;
}

function openOperation(button) {
  const name = button.dataset.operation;
  const setting = button.dataset.setting;
  const operation = name === "system-settings" ? systemSettings[setting] : operations[name];
  if (!operation || !page.configured || page.writing || dialog.open) return;
  if (profile.open) profile.close();
  const target = button.dataset.username;
  const selected = target ? [target] : Array.from(page.selectedUsers);
  const remarkUser = name === "user-remark" && button.dataset.username
    ? users().find(user => user.username === button.dataset.username) : null;
  const session = name === "session-kill" && button.dataset.session
    ? page.data["active-sessions"]?.find(row => valueText(row.session_id) === button.dataset.session) : null;
  page.command = { name, operation, trigger: button, body: null, confirming: false };
  byId("operationTitle").textContent = operation.title;
  note("operationHelp", operation.identity ? `${byId("identityScope").textContent} ${operation.help}` : operation.help || "");
  note("operationError", "");
  fields.replaceChildren();
  for (const definition of operation.fields || []) {
    if (session) break;
    const initial = remarkUser && definition.key === "username" ? remarkUser.username
      : remarkUser && definition.key === "remark" ? remarkUser.remark
      : definition.key === "session_id" ? button.dataset.session
      : definition.key === "is_banned" && button.dataset.banned !== undefined ? button.dataset.banned !== "true"
      : !operation.target ? undefined
      : definition.key === "usernames" ? selected.join("\n")
      : definition.key === "username" && selected.length === 1 ? selected[0] : undefined;
    const field = fieldControl(definition, initial);
    if (target && definition.key === "username") field.querySelector("input").readOnly = true;
    fields.append(field);
  }
  if (operation.batch) fields.append(batchEditor(operation.batch, name === "user-expiry" ? selected : []));
  byId("operationSubmit").classList.toggle("agent-danger", !!operation.danger);
  showEntry();
  dialog.showModal();
  if (session) {
    confirm({ session_id: button.dataset.session }, [
      ["观看用户", valueText(session.user_name || session.user_id) || "未知"],
      ["媒体", valueText(session.playback_hint_title || session.item_name || session.item_id) || "未知"],
      ["设备", [session.device_name, session.client_name || session.client].map(valueText).filter(Boolean).join(" · ") || "未知"],
      ["会话 ID", button.dataset.session],
    ]);
  } else if (setting && button.dataset.value !== undefined) {
    confirm({ system: { [setting]: button.dataset.value === "true" } }, [[operation.title, button.textContent.trim()]]);
  } else if (!fields.children.length) confirm({}, []);
  else fields.querySelector("input:not([readonly]), select, textarea")?.focus();
}

function collect(scope, definitions) {
  const body = {}, review = [], read = definition => scope.querySelector(`[name="${definition.key}"]`).value;
  for (const definition of definitions) {
    const raw = read(definition);
    let value;
    if (definition.type === "boolean") value = raw === "true";
    else if (definition.type === "number") value = Number(raw);
    else if (definition.type === "lines") value = [...new Set(raw.split(/\r?\n/).map(name => name.trim()).filter(Boolean))];
    else if (definition.password) value = raw;
    else value = raw.trim();
    if ((typeof value === "string" && !value && definition.required) || (Array.isArray(value) && !value.length)) throw new Error(`请输入${definition.label}。`);
    if (value === "" && definition.omitEmpty) continue;
    if (definition.type === "number" && (raw === "" || value < 0 ||
        (definition.decimal ? !Number.isFinite(value) : !Number.isSafeInteger(value)))) {
      throw new Error(`请输入有效的${definition.label}。`);
    }
    body[definition.key] = value;
    const summary = definition.type === "secret" ? (value ? "已填写" : "未填写")
      : definition.type === "boolean" ? (value ? definition.yes : definition.no)
      : Array.isArray(value) ? value.join("、") : value === "" ? "清空" : String(value);
    review.push([definition.label, summary]);
  }
  return { body, review };
}

function readOperation(operation) {
  const { batch } = operation;
  if (batch) {
    const names = new Set();
    const body = [], review = [];
    for (const row of fields.querySelectorAll("fieldset")) {
      const input = collect(row, batch.fields);
      const name = input.body[batch.target];
      if (names.has(name)) throw new Error(`账号「${name}」重复，请保留一项。`);
      names.add(name);
      body.push(input.body);
      review.push([name, input.review.slice(1).map(([, value]) => value).join(" · ")]);
    }
    return { body: { [batch.key]: body }, review };
  }
  const input = collect(fields, operation.fields || []);
  if (page.command.name === "user-settings" && !Object.keys(input.body).length) throw new Error("请填写新的 Cookie 或缓存路径。");
  if (page.command.name === "user-edit" && !Object.hasOwn(input.body, "password")) {
    input.body.password = null;
    input.review.push(["新密码", "不修改"]);
  }
  if (operation.wrap) input.body = { [operation.wrap]: input.body };
  return input;
}

function showEntry() {
  page.command.confirming = false;
  page.command.body = null;
  fields.hidden = false;
  byId("confirmOperation").hidden = true;
  byId("operationBack").textContent = "取消";
  byId("operationSubmit").textContent = "继续";
  note("operationError", "");
  operationBody.scrollTop = 0;
}

function confirm(body, review) {
  page.command.confirming = true;
  page.command.body = body;
  fields.hidden = true;
  byId("confirmEffect").textContent = page.command.operation.effect;
  byId("confirmFields").innerHTML = review.map(([label, value]) => `<div><dt>${escape(label)}</dt><dd>${escape(value)}</dd></div>`).join("");
  byId("confirmOperation").hidden = false;
  byId("operationBack").textContent = fields.children.length ? "返回修改" : "取消";
  byId("operationSubmit").textContent = page.command.name === "session-kill" ? "结束播放" : "确认执行";
  operationBody.scrollTop = 0;
  byId("confirmHeading").focus({ preventScroll: true });
  note("operationError", "");
}

function operationError(message) {
  note("operationError", message);
  operationBody.scrollTop = operationBody.scrollHeight;
}

function writeState(writing) {
  page.writing = writing;
  form.setAttribute("aria-busy", String(writing));
  for (const id of ["operationSubmit", "operationBack", "closeOperation"]) byId(id).disabled = writing;
  byId("operationSubmit").textContent = writing ? "正在提交…"
    : page.command.name === "session-kill" ? "结束播放" : "确认执行";
  setOperations();
}

function successMessage(command, result) {
  const message = typeof result.message === "string" ? result.message.slice(0, 320) : "";
  if (command.name === "drive-check" && typeof result.data?.valid === "boolean") {
    return result.data.valid ? "网盘挂载检查通过。" : "网盘检查返回异常，请到 NextEmby 检查管理员网盘。";
  }
  if (result.data?.valid === false) return message || "请求已处理，115 Cookie 校验未通过。";
  if (command.name === "admin-password" && page.adminConfigured) {
    return "NextEmby 已接受重置请求。请在 NovaEmby 插件设置中同步新的管理员账号和密码。";
  }
  return message || (command.name === "restart" ? "已提交重启请求。服务恢复后刷新。" : `${command.operation.title}已完成。`);
}

async function submit(event) {
  event.preventDefault();
  const command = page.command;
  if (!command || page.writing) return;
  if (!command.confirming) {
    try { const { body, review } = readOperation(command.operation); confirm(body, review); }
    catch (error) { operationError(error.message); }
    return;
  }
  note("operationError", "");
  note("agentResult", "");
  const settingReceipt = command.operation.result;
  if (settingReceipt) note(settingReceipt, "");
  if (command.name === "user-remark") page.read?.abort();
  writeState(true);
  let applied = false;
  try {
    const result = await api(command.name, { body: command.body });
    if (command.name === "user-remark" && result.data?.valid !== false) {
      showRemarkSaved(command.body.username, command.body.remark);
    } else if (settingReceipt) {
      const selected = command.trigger.dataset.value === undefined ? "" : command.trigger.textContent.trim();
      note(settingReceipt, result.data?.valid === false ? successMessage(command, result)
        : selected ? `本次提交：${selected}，NextEmby 已确认保存。` : "NextEmby 已确认保存本次回源设置。");
    } else {
      note("agentResult", successMessage(command, result));
    }
    command.body = null;
    applied = true;
  } catch (error) {
    operationError(error.name === "TimeoutError" || error instanceof TypeError
      ? "没有收到操作结果。请先刷新核对状态，再决定是否重试。" : error.message);
  } finally {
    writeState(false);
  }
  if (applied) {
    dialog.close();
    if (command.name !== "restart" && command.name !== "user-remark" && !settingReceipt) reload();
  }
}

async function afterDialogExit(element, cleanup) {
  // Resolve the post-close style so the running display transition is observable.
  const visible = getComputedStyle(element).display !== "none";
  if (visible) await Promise.allSettled(element.getAnimations().map(animation => animation.finished));
  if (!element.open) cleanup();
}

function bind() {
  byId("skip").href = `${location.pathname}${location.search}#agentMain`;
  byId("agentFooter").hidden = window.self === window.top;
  window.journalTheme.sync();
  byId("theme").onclick = window.journalTheme.toggle;
  byId("refresh").onclick = () => reload({ check: true });
  const tabs = Object.keys(payloadFor);
  tabs.forEach((name, index) => {
    const button = byId(`${name}Tab`);
    button.onclick = () => activate(name);
    button.onkeydown = event => {
      let next;
      if (event.key === "Home") next = 0;
      else if (event.key === "End") next = tabs.length - 1;
      else if (event.key === "ArrowLeft") next = (index + tabs.length - 1) % tabs.length;
      else if (event.key === "ArrowRight") next = (index + 1) % tabs.length;
      if (next === undefined) return;
      event.preventDefault();
      activate(tabs[next], true);
    };
  });
  document.body.addEventListener("click", event => {
    const trigger = event.target.closest("[data-operation]");
    if (trigger) openOperation(trigger);
    const user = event.target.closest("[data-user-detail]");
    if (user) userProfile(user.dataset.userDetail);
  });
  byId("closeUserDetail").onclick = () => profile.close();
  profile.addEventListener("close", () => {
    afterDialogExit(profile, () => byId("userDetailBody").replaceChildren());
  });
  byId("agentUsers").onchange = event => {
    const box = event.target.closest("input[data-username]");
    if (!box) return;
    if (box.checked) page.selectedUsers.add(box.dataset.username);
    else page.selectedUsers.delete(box.dataset.username);
    selectionStatus();
  };
  const updateUsers = () => {
    if (page.data["users-list"]) note("usersNotice", renderUsers(page.data["users-list"]));
  };
  byId("agentUserSearch").oninput = updateUsers;
  byId("agentUserStatus").onchange = updateUsers;
  byId("selectVisibleUsers").onchange = event => {
    for (const box of byId("agentUsers").querySelectorAll("input[data-username]")) {
      box.checked = event.target.checked;
      if (box.checked) page.selectedUsers.add(box.dataset.username);
      else page.selectedUsers.delete(box.dataset.username);
    }
    selectionStatus();
  };
  byId("clearSelection").onclick = () => { page.selectedUsers.clear(); updateUsers(); byId("agentUserSearch").focus(); };
  form.onsubmit = submit;
  byId("closeOperation").onclick = () => { if (!page.writing) dialog.close(); };
  byId("operationBack").onclick = () => {
    if (page.writing) return;
    if (page.command?.confirming && fields.children.length) { showEntry(); fields.querySelector("input:not([readonly]), select, textarea")?.focus(); }
    else dialog.close();
  };
  dialog.addEventListener("cancel", event => { if (page.writing) event.preventDefault(); });
  dialog.addEventListener("close", () => {
    if (dialog.open) return;
    const trigger = page.command?.trigger;
    page.command = null;
    if (trigger?.isConnected && !trigger.disabled) trigger.focus({ preventScroll: true });
    afterDialogExit(dialog, () => {
      fields.replaceChildren();
      byId("confirmFields").replaceChildren();
    });
  });
  connection(null);
  reload({ check: true });
  window.setInterval(refreshMonitor, monitorInterval);
  document.addEventListener("visibilitychange", refreshMonitor);
}

bind();
