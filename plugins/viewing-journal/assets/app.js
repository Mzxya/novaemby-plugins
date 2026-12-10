import { hydrateUserAvatars, nextEmbyAvatar, userAvatar } from "./identity.js";

const byId = id => document.getElementById(id);
const base = new URL(document.baseURI).pathname.replace(/\/$/, "");
const escape = value => String(value ?? "").replace(/[&<>"']/g, character => ({
  "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
})[character]);
const pathID = value => value && value !== "." && value !== ".." ? encodeURIComponent(value) : "";
const dateFmt = new Map();
const state = { screen: "overview", days: 30, user: "", zone: "UTC", page: 1, pages: 1, filters: {}, itemName: "", nextEmbyConfigured: false, rendered: new Set() };
const screens = { overview: "观看记录", records: "播放时间线", accountTraffic: "账号流量" };
const returnKey = `novaemby.viewing-journal.return:${base}`;
const states = { playing: "播放中", paused: "已暂停", completed: "已看完", stopped: "未看完", stale: "状态待确认" };
const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 });
const calendarLabel = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric", timeZone: "UTC" });
const calendarWithWeekday = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric", weekday: "long", timeZone: "UTC" });
const kinds = { Movie: "电影", Episode: "剧集", Series: "剧集", Season: "剧集" };
const sources = { ORID: "源盘直连", EMBY: "本地直通", SHARE: "分享链接", SHA1: "SHA1 校验命中", O2P: "源网盘秒传", P2P: "分布式秒传", ED2K: "云下载", SHIELD: "NextFind 顶替" };

function fmtDate(value, style) {
  const date = new Date(value);
  if (!value || !Number.isFinite(date.getTime())) return "—";
  const key = `${state.zone}:${style}`;
  if (!dateFmt.has(key)) {
    const options = style === "clock" ? { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }
      : { month: "2-digit", day: "2-digit", ...(style === "day" ? { year: "numeric" } : {}) };
    dateFmt.set(key, new Intl.DateTimeFormat("zh-CN", { timeZone: state.zone, ...options }));
  }
  return dateFmt.get(key).format(date);
}

function duration(seconds) {
  const whole = Math.max(0, Math.floor(Number(seconds)) || 0);
  if (whole < 60) return `${whole} 秒`;
  const minutes = Math.floor(whole / 60);
  const hours = Math.floor(minutes / 60);
  return hours ? `${hours} 小时 ${minutes % 60} 分钟` : `${minutes} 分钟`;
}

async function json(url, signal, timeoutMS = 9000) {
  const timeout = AbortSignal.timeout(timeoutMS);
  const response = await fetch(url, {
    credentials: "same-origin", headers: { Accept: "application/json" },
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  });
  if (response.status === 401) throw new Error("请重新登录 NovaEmby。");
  if (response.status === 403) throw new Error("当前账号没有访问权限。");
  if (!response.ok) throw new Error(`读取失败（${response.status}）`);
  return response.json();
}

let viewer;
const catalog = new Map();
function catalogItem(itemId) {
  const item = pathID(itemId);
  if (!item) return Promise.resolve(null);
  if (!catalog.has(item)) {
    viewer ??= json("/api/v1/auth/me").then(user => pathID(String(user.userId ?? ""))).catch(() => "");
    const request = viewer.then(user => user ? json(`/Users/${user}/Items/${item}`) : null)
      .then(data => data?.Id || data?.Name ? data : null).catch(() => null);
    if (catalog.size >= 80) catalog.delete(catalog.keys().next().value);
    catalog.set(item, request);
  }
  return catalog.get(item);
}

const artQueue = [];
let artActive = 0;
const seen = "IntersectionObserver" in window ? new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (!entry.isIntersecting) continue;
    seen.unobserve(entry.target);
    enqueueArt(entry.target);
  }
}, { rootMargin: "150px" }) : null;

function artwork(record) {
  return `<span class="artwork" data-item="${escape(record.itemId)}" data-series="${escape(record.seriesId)}">
    <span class="film-mark" aria-hidden="true"></span></span>`;
}

function imagePath(id, type, tag, width) {
  const item = pathID(id);
  if (!item) return null;
  const query = new URLSearchParams({ maxWidth: String(width) });
  if (tag) query.set("tag", tag);
  return `/Items/${item}/Images/${type}?${query}`;
}

async function resolveArt(cover) {
  const { item, series } = cover.dataset;
  if (!pathID(item)) return;
  const media = await catalogItem(item);
  if (!cover.isConnected) return;
  const id = media?.Id ? String(media.Id) : item;
  const seriesId = media?.SeriesId ? String(media.SeriesId) : series;
  const seriesPrimary = seriesId && imagePath(seriesId, "Primary", media?.SeriesPrimaryImageTag, 380);
  const primary = imagePath(id, "Primary", media?.ImageTags?.Primary, 380);
  const art = `${base}/art/${pathID(item)}`;
  const choices = new Set([seriesPrimary, primary, `${art}/primary`]);
  const img = new Image();
  img.alt = "";
  img.decoding = "async";
  for (const url of choices) {
    if (!url || !cover.isConnected) continue;
    const loaded = await new Promise(resolve => {
      function finish(result) {
        clearTimeout(timer);
        img.onload = img.onerror = null;
        resolve(result);
      }
      const timer = setTimeout(() => finish(false), 4500);
      img.onload = () => finish(true);
      img.onerror = () => finish(false);
      img.src = url;
    });
    if (loaded && cover.isConnected) {
      cover.dataset.loaded = "";
      cover.append(img);
      break;
    }
  }
}

function pumpArt() {
  while (artActive < 5 && artQueue.length) {
    const cover = artQueue.shift();
    if (!cover.isConnected) continue;
    artActive++;
    resolveArt(cover).catch(() => {}).finally(() => { artActive--; pumpArt(); });
  }
}
function enqueueArt(cover) { artQueue.push(cover); pumpArt(); }
function hydrate(root) {
  hydrateUserAvatars(root);
  for (const cover of root.querySelectorAll(".artwork[data-item]:not([data-hydrated])")) {
    cover.dataset.hydrated = "";
    if (seen && root !== byId("detail")) seen.observe(cover);
    else enqueueArt(cover);
  }
}
function replaceArtList(root, markup) {
  const focused = root.contains(document.activeElement) ? document.activeElement.dataset.record : null;
  if (seen) for (const cover of root.querySelectorAll("[data-hydrated]")) seen.unobserve(cover);
  root.innerHTML = markup;
  if (focused) Array.from(root.querySelectorAll("[data-record]"))
    .find(button => button.dataset.record === focused)?.focus({ preventScroll: true });
}

function filmTitle(record) {
  if (record.seriesName && record.seriesName !== record.title) {
    return [record.seriesName, record.title].filter(Boolean).join(" · ");
  }
  return record.title || "未命名内容";
}

function playbackSpeedValue(value) {
  if (value === undefined || value === null || String(value).trim() === "") return "";
  const speed = String(value).trim();
  const numericSpeed = Number(speed);
  return Number.isFinite(numericSpeed) ? number.format(numericSpeed) : speed;
}

function liveNetworkMarkup(record) {
  const session = record.nextEmby;
  const metrics = [];
  if (session?.bitrateMbps > 0) {
    metrics.push(`<span><span class="live-network-label">码率</span><b>${number.format(session.bitrateMbps)} Mbps</b></span>`);
  }
  if (session?.limitMbps > 0) {
    metrics.push(`<span><span class="live-network-label">CDN 限速</span><b>${number.format(session.limitMbps)} Mbps</b></span>`);
  }
  const speed = playbackSpeedValue(session?.speed);
  if (speed) {
    metrics.push(`<span><span class="live-network-label">速度</span><b>${escape(speed)}</b></span>`);
  }
  return metrics.length ? `<small class="live-network">${metrics.join("")}</small>` : "";
}

function playbackPercent(record) {
  const { positionTicks, runtimeTicks, positionReported } = record;
  if (!Number.isFinite(runtimeTicks) || runtimeTicks <= 0 ||
      !Number.isFinite(positionTicks) || positionTicks < 0 ||
      (positionTicks === 0 && !positionReported)) return null;
  return Math.min(positionTicks >= runtimeTicks ? 100 : 99, Math.round(positionTicks / runtimeTicks * 100));
}

function progressMarkup(record) {
  const percent = playbackPercent(record);
  if (percent === null) return "";
  const label = record.state === "stopped" ? "退出时进度" : "播放进度";
  const caption = record.state === "stopped" ? `退出时 ${percent}%` : `${percent}%`;
  return `<progress value="${percent}" max="100" aria-label="${label} ${percent}%"></progress><span>${caption}</span>`;
}

function trafficAmount(megabytes) {
  if (!(megabytes > 0) || !Number.isFinite(megabytes)) return "";
  const units = ["MB", "GB", "TB"];
  let amount = megabytes;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) {
    amount /= 1024;
    unit++;
  }
  return `${amount < 0.1 ? "<0.1" : number.format(amount)} ${units[unit]}`;
}

const trafficReasons = {
  pending: "等待 NextEmby 结算。连续播放时，在该账号最后一集结束后结算。",
  overlap: "同一账号同时播放，或在结算前已开始下一次播放",
  no_baseline: "没有采集到开播时的账号流量",
  stop_timeout: "播放连接超时，未收到正常退出事件",
  late_stop: "收到退出事件时已超出采样时间",
  account_changed: "播放期间账号名称发生变化",
  admin_required: "需要配置 NextEmby 管理员账号",
  interrupted: "插件重启或 NextEmby 配置变化，采集已中断",
  account_unavailable: "NextEmby 未返回该账号的流量",
  stats_unavailable: "未能读取 NextEmby 流量统计",
  no_increase: "结算窗口内未观测到账号流量增加",
  totals_conflict: "近 24 小时与近 7 天的流量增量不一致",
  unsettled: "结算窗口内未取得连续一致的流量增量",
  missing_playback_time: "缺少播放时长，无法分配账号流量",
};

const trafficBases = new Map([
  ["", { label: "账号增量", detail: "来自该账号的流量增量" }],
  ["account_split", { label: "账号分摊", detail: "按该账号流量分摊" }],
  ["bitrate", { label: "码率换算", detail: "按本次码率与播放时长换算" }],
]);
function trafficBasis(source) {
  // A single settled session uses an empty source, omitted from stored rows.
  return trafficBases.get(source ?? "") || { label: "来源未知", detail: "估算来源未知" };
}

function playbackTrafficText(record) {
  const amount = trafficAmount(record.trafficEstimateMB);
  if (amount) {
    const basis = trafficBasis(record.trafficEstimateSource);
    const pending = record.trafficStatus === "pending" ? "，待账号流量结算" : "";
    return `约 ${amount} · ${basis.detail}${pending}`;
  }
  return trafficReasons[record.trafficStatus] ||
    (record.endedAt ? "这条记录没有保存流量估算或缺失原因" : "");
}

function playbackNetwork(record) {
  const session = record.nextEmby;
  if (!state.nextEmbyConfigured && !record.playbackCity && !session && !record.trafficStatus && !record.trafficEstimateMB) return [];
  const route = [session?.mode === "omni" ? "NextFind 超维搜索" : "", sources[session?.source]].filter(Boolean).join(" · ");
  const speed = playbackSpeedValue(session?.speed);
  return [
    ["播放地（IP 归属地）", record.playbackCity || "未采集"],
    ["视频码率", session?.bitrateMbps > 0 ? `${number.format(session.bitrateMbps)} Mbps` : ""],
    ["速度", speed],
    ["CDN 限速", session?.limitMbps > 0 ? `${number.format(session.limitMbps)} Mbps` : ""],
    ["播放线路", route], ["客户端版本", session?.appVersion],
  ].filter(([, value]) => value);
}

function filmTraffic(record) {
  if (!record.endedAt) return "";
  const amount = trafficAmount(record.trafficEstimateMB);
  if (amount) {
    const basis = trafficBasis(record.trafficEstimateSource);
    const pending = record.trafficStatus === "pending" ? " · 待结算" : "";
    return `<span class="film-traffic" title="${escape(playbackTrafficText(record))}"><b>约 ${escape(amount)}</b> <span class="traffic-basis">${basis.label}${pending}</span></span>`;
  }
  if (!state.nextEmbyConfigured && !record.trafficStatus) return "";
  const status = record.trafficStatus === "pending" ? "流量结算中" : "未估算流量";
  return `<span class="film-traffic film-traffic-missing" title="${escape(playbackTrafficText(record))}">${status}</span>`;
}

function filmRow(record, recent, live = false) {
  const date = fmtDate(record.startedAt, "short");
  const clock = fmtDate(record.startedAt, "clock");
  const title = filmTitle(record);
  const userName = record.userName || record.userId || "未知用户";
  const meta = live
    ? [userName, record.device, record.client].filter(Boolean).join(" · ")
    : [userName, kinds[record.kind] || "视频", !recent && record.device].filter(Boolean).join(" · ");
  const metaMarkup = `<small class="user-identity film-user">${userAvatar(userName, record.userId)}<span>${escape(meta)}</span></small>`;
  const liveNetwork = live ? liveNetworkMarkup(record) : "";
  const city = record.playbackCity ? `<small class="film-city">${escape(record.playbackCity)}</small>` : "";
  const percent = playbackPercent(record);
  const percentage = percent === null ? "" : live || recent
    ? `<span class="film-percent"><span class="sr-only">播放进度 </span>${percent}%</span>`
    : `<small class="timeline-progress">${progressMarkup(record)}</small>`;
  const elapsed = !recent && !live ? `<small>${duration(record.durationSeconds)}</small>` : "";
  return `<button type="button" class="film-row" data-record="${escape(record.id)}">
    ${artwork(record)}
    <span class="film-info"><strong>${escape(title)}</strong>${metaMarkup}${city}${liveNetwork}</span>
    <span class="film-facts">
      ${live ? "" : `<span class="film-time"><time datetime="${escape(record.startedAt)}">${clock}</time>${recent ? `<small>${date}</small>` : ""}</span>`}
      <span class="film-state"${live ? ` data-state="${escape(record.state)}"` : ""}><span class="film-status">${states[record.state] || "—"}</span>${live || recent ? percentage : elapsed + percentage + filmTraffic(record)}</span>
    </span>
    <span class="row-arrow" aria-hidden="true">→</span>
  </button>`;
}

function chartUnit(seconds) {
  if (seconds === 0) return "0";
  if (seconds >= 3600) return `${number.format(seconds / 3600)} 小时`;
  if (seconds >= 60) return `${number.format(seconds / 60)} 分`;
  return `${seconds} 秒`;
}

const durationSteps = [15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 21600, 43200, 86400];
let trendDays = [], trendMetric = "duration", trendCeiling = 0, selectedTrendDay = -1, pickedTrendDate = "";

function drawTrafficLine() {
  const canvas = byId("trafficLine");
  if (canvas.hidden || !trendCeiling) return;
  const context = canvas.getContext("2d");
  const { width, height } = canvas.getBoundingClientRect();
  if (!context || !width || height <= 8) return;
  const ratio = window.devicePixelRatio || 1;
  canvas.width = Math.round(width * ratio);
  canvas.height = Math.round(height * ratio);
  context.scale(ratio, ratio);
  context.strokeStyle = context.fillStyle = getComputedStyle(canvas).color;
  context.lineWidth = 2;
  context.lineJoin = "round";
  context.lineCap = "round";

  const points = trendDays.map((day, index) => day.trafficPlays > 0
    ? [(index + .5) * width / trendDays.length, 4 + (1 - day.trafficEstimateMB / trendCeiling) * (height - 8)]
    : null);
  context.beginPath();
  let previous = null;
  for (const point of points) {
    if (point) {
      if (previous) context.lineTo(...point);
      else context.moveTo(...point);
    }
    previous = point;
  }
  context.stroke();
  points.forEach((point, index) => {
    if (!point) return;
    const radius = index === selectedTrendDay ? 4 : trendDays.length > 45 ? 1.8 : 2.5;
    context.beginPath();
    context.arc(...point, radius, 0, Math.PI * 2);
    context.fill();
  });
}

function chart(daily) {
  trendDays = daily;
  const traffic = trendMetric === "traffic";
  const max = Math.max(0, ...daily.map(day => traffic ? day.trafficEstimateMB || 0 : day.seconds));
  const scale = max >= 1024 ** 2 ? [1024 ** 2, "TB"] : max >= 1024 ? [1024, "GB"] : [1, "MB"];
  const trafficStep = max / (3 * scale[0]);
  const magnitude = trafficStep > 0 ? Math.max(.1, 10 ** Math.floor(Math.log10(trafficStep))) : 1;
  const step = traffic
    ? ([1, 2, 5, 10].find(size => size * magnitude >= trafficStep) || 10) * magnitude
    : durationSteps.find(size => size >= max / 3) || Math.ceil(max / 10800) * 3600;
  trendCeiling = traffic ? step * scale[0] * 3 : step * 3;
  byId("chartScale").replaceChildren(...(max ? [step * 3, step * 2, step, 0] : traffic ? [] : [0]).map(value => {
    const tick = document.createElement("span");
    tick.textContent = traffic ? `${number.format(value)} ${scale[1]}` : chartUnit(value);
    return tick;
  }));
  const bars = byId("chart");
  const hadFocus = bars.contains(document.activeElement);
  const line = byId("trafficLine");
  line.hidden = !traffic || !max;
  byId("trafficEmpty").hidden = !traffic || !!max;
  bars.setAttribute("aria-label", traffic ? "每日播放流量估算" : "每日会话时长");
  byId("chartHint").textContent = traffic
    ? "按开播日期汇总已估算的流量，缺少估算的日期留空。"
    : "选择日期，查看当天的会话时长和播放次数。";
  byId("viewAccountTraffic").hidden = !traffic;
  const picker = byId("chartDate");
  const from = daily[0]?.date || "", to = daily.at(-1)?.date || "";
  picker.min = from;
  picker.max = to;
  picker.disabled = !daily.length;
  const first = daily.find(day => day.date === pickedTrendDate) ||
    daily.findLast(day => traffic ? day.trafficPlays > 0 : day.plays > 0) || daily.findLast(day => day.plays > 0) || daily.at(-1);
  picker.value = first?.date || "";
  bars.replaceChildren();
  bars.classList.toggle("dense", daily.length > 45);
  bars.classList.toggle("flat", !max);
  bars.classList.toggle("traffic-chart", traffic);
  let selected = daily.indexOf(first);
  const action = byId("dayRecords");
  const select = (index, { focus = false, picked = false } = {}) => {
    const day = daily[index];
    if (!day) { picker.value = daily[selected]?.date || ""; return; }
    selected = index;
    selectedTrendDay = index;
    if (picked) pickedTrendDate = day.date;
    for (const [i, button] of Array.from(bars.children).entries()) {
      button.setAttribute("aria-pressed", String(i === index));
      button.tabIndex = i === index ? 0 : -1;
    }
    picker.value = day.date;
    byId("dayTitle").textContent = calendarWithWeekday.format(new Date(day.date));
    const amount = trafficAmount(day.trafficEstimateMB);
    byId("dayDuration").textContent = traffic ? (amount ? `约 ${amount}` : "暂无流量估算") : duration(day.seconds);
    const count = `${number.format(day.plays)} 次播放`;
    byId("daySummary").textContent = day.plays
      ? (traffic ? `${number.format(day.trafficPlays || 0)} / ${number.format(day.plays)} 次有估算` : count)
      : "当天没有播放记录";
    action.disabled = !day.plays;
    if (focus) bars.children[index].focus({ preventScroll: true });
    drawTrafficLine();
  };
  for (const [i, day] of daily.entries()) {
    const column = document.createElement("button");
    column.type = "button";
    if (!traffic) {
      column.style.setProperty("--level", max ? day.seconds / trendCeiling : 0);
      if (!day.seconds && day.plays) column.dataset.instant = "";
    }
    const amount = trafficAmount(day.trafficEstimateMB);
    const metric = traffic
      ? (amount ? `流量约 ${amount}，${day.trafficPlays} 次播放有估算` : "暂无流量估算")
      : `会话时长 ${duration(day.seconds)}`;
    const name = `${day.date}，${day.plays} 次播放，${metric}`;
    column.setAttribute("aria-label", name);
    column.title = name;
    column.onclick = () => select(i, { picked: true });
    column.onkeydown = event => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      event.preventDefault();
      const next = Math.max(0, Math.min(daily.length - 1, i + (event.key === "ArrowLeft" ? -1 : 1)));
      select(next, { picked: true, focus: true });
    };
    bars.append(column);
  }
  picker.onchange = () => select(daily.findIndex(day => day.date === picker.value), { picked: true });
  if (first) select(daily.indexOf(first), { focus: hadFocus });
  else {
    byId("dayTitle").textContent = "暂无日期";
    byId("dayDuration").textContent = "";
    byId("daySummary").textContent = "暂无播放记录";
    action.disabled = true;
  }
  action.onclick = () => {
    const day = daily[selected];
    if (!day?.plays) return;
    byId("searchForm").reset();
    byId("filters").reset();
    byId("to").setCustomValidity("");
    state.filters = { from: day.date, to: day.date };
    state.page = 1;
    byId("from").value = byId("to").value = day.date;
    filterSummary();
    navigate("records");
    byId("pageTitle").focus();
  };
  const shortDate = date => date?.slice(5).replace("-", "/") || "";
  byId("chartStart").textContent = shortDate(from);
  byId("chartMiddle").textContent = shortDate(daily[Math.floor((daily.length - 1) / 2)]?.date);
  byId("chartEnd").textContent = shortDate(to);
  byId("dateRange").textContent = daily.length ? `${from.replaceAll("-", "/")} — ${to.replaceAll("-", "/")}` : "";
}

let shown = new Map();
let liveShown = new Map(), liveRequest, liveUser, liveMarkup;
const compactLive = matchMedia("(max-width: 760px)");
const liveFilmInfo = new WeakMap();
let liveDrawerMarkup = "", liveDrawerUsersMarkup = "";

function showLive(rows, message) {
  const users = new Set(rows.map(row => row.userId || row.userName).filter(Boolean)).size;
  const summary = message || (rows.length ? `${users} 位用户 · ${rows.length} 个会话` : "当前没有活跃播放");
  const label = byId("liveSummary");
  if (label.textContent !== summary) label.textContent = summary;
  byId("liveCollapse").hidden = rows.length === 0;
  liveShown = new Map(rows.map(row => [row.id, row]));
  renderLiveList(rows);
  if (byId("liveSessions").open) renderLiveDrawer();
}

function renderLiveList(rows = [...liveShown.values()]) {
  const host = byId("activeRows");
  const toggle = byId("liveToggle");
  const limit = compactLive.matches ? 2 : 3;
  const hasMore = rows.length > limit;
  toggle.hidden = !hasMore;
  toggle.setAttribute("aria-label", `查看全部 ${rows.length} 个播放会话`);
  if (hasMore) toggle.firstElementChild.textContent = `查看全部 ${rows.length} 个会话`;
  const visible = rows.slice(0, limit);
  const markup = visible.map(row => filmRow(row, false, true)).join("");
  if (markup === liveMarkup) return;
  liveMarkup = markup;

  const template = document.createElement("template");
  template.innerHTML = markup;
  const previous = new Map(Array.from(host.children, row => [row.dataset.record, row]));
  const focused = host.contains(document.activeElement) ? document.activeElement.dataset.record : "";
  let cursor = host.firstElementChild;
  for (const next of Array.from(template.content.children)) {
    const row = previous.get(next.dataset.record) || next;
    const nextInfo = next.querySelector(".film-info");
    const infoMarkup = nextInfo.innerHTML;
    if (row !== next) {
      const cover = row.querySelector(".artwork");
      const nextCover = next.querySelector(".artwork");
      if (cover.dataset.item !== nextCover.dataset.item || cover.dataset.series !== nextCover.dataset.series) {
        seen?.unobserve(cover);
        cover.replaceWith(nextCover);
      }
      if (liveFilmInfo.get(row) !== infoMarkup) {
        const info = row.querySelector(".film-info");
        const avatar = info.querySelector(".user-avatar");
        const nextAvatar = nextInfo.querySelector(".user-avatar");
        if (avatar.dataset.avatarId === nextAvatar.dataset.avatarId &&
            avatar.firstElementChild.textContent === nextAvatar.firstElementChild.textContent) {
          nextAvatar.replaceWith(avatar);
        }
        info.replaceWith(nextInfo);
      }
      const currentState = row.querySelector(".film-state");
      const nextState = next.querySelector(".film-state");
      if (!currentState.isEqualNode(nextState)) currentState.replaceWith(nextState);
    }
    liveFilmInfo.set(row, infoMarkup);
    previous.delete(row.dataset.record);
    if (row !== cursor) host.insertBefore(row, cursor);
    cursor = row.nextElementSibling;
  }
  for (const row of previous.values()) {
    seen?.unobserve(row.querySelector(".artwork"));
    row.remove();
  }
  host.hidden = !rows.length;
  if (focused && document.activeElement === document.body) {
    const row = Array.from(host.children).find(entry => entry.dataset.record === focused);
    (row || (toggle.hidden ? byId("liveHeading") : toggle)).focus({ preventScroll: true });
  }
  hydrate(host);
}

function liveDrawerSessionTitle(row) {
  const series = row.seriesName && row.seriesName !== row.title ? row.seriesName : "";
  const title = series || row.title || "未命名内容";
  const episode = Number.isInteger(row.seasonNumber) && Number.isInteger(row.episodeNumber)
    ? `第 ${row.seasonNumber} 季 · 第 ${row.episodeNumber} 集`
    : Number.isInteger(row.episodeNumber) ? `第 ${row.episodeNumber} 集` : "";
  const detail = [episode, series && row.title !== series ? row.title : ""].filter(Boolean).join(" · ");
  return { title, detail };
}

function liveDrawerGroupRows(rows) {
  const groups = new Map();
  for (const row of rows) {
    const key = row.userId || row.userName || "";
    if (!groups.has(key)) groups.set(key, { key, userId: row.userId, name: row.userName || row.userId || "未知用户", rows: [] });
    groups.get(key).rows.push(row);
  }
  return [...groups.values()].sort((a, b) => a.name.localeCompare(b.name, "zh-CN"));
}

function liveDrawerSession(row) {
  const progress = playbackPercent(row);
  const { title, detail: episode } = liveDrawerSessionTitle(row);
  const subtitle = [row.device, row.client, row.playbackCity].filter(Boolean).join(" · ");
  const state = states[row.state] || "—";
  const network = liveNetworkMarkup(row);
  return `<li><button type="button" class="live-session" data-record="${escape(row.id)}">
    ${artwork(row)}
    <span class="live-session-info">
      <strong>${escape(title)}</strong>
      ${episode ? `<small class="live-episode">${escape(episode)}</small>` : ""}
      ${subtitle ? `<small>${escape(subtitle)}</small>` : ""}
      ${network}
    </span>
    <span class="live-session-state">
      <span class="live-status" data-state="${escape(row.state)}">${escape(state)}</span>
      ${progress === null ? "" : `<span class="live-progress"><progress class="live-progress-track" max="100" value="${progress}" aria-label="${progress}% 播放进度"></progress><span>${progress}%</span></span>`}
    </span>
  </button></li>`;
}

function renderLiveDrawer() {
  const dialog = byId("liveSessions");
  if (!dialog.open) return;
  const rows = [...liveShown.values()];
  const groups = liveDrawerGroupRows(rows);
  byId("liveDrawerSummary").textContent = rows.length
    ? `${groups.length} 位用户 · ${rows.length} 个会话`
    : "当前没有活跃播放";

  const filter = byId("liveUserFilter");
  const usersMarkup = ['<option value="">全部用户</option>', ...groups.map(group =>
    `<option value="${escape(group.key)}">${escape(group.name)}</option>`
  )].join("");
  if (usersMarkup !== liveDrawerUsersMarkup) {
    const selectedUser = filter.value;
    filter.innerHTML = usersMarkup;
    filter.value = [...filter.options].some(option => option.value === selectedUser) ? selectedUser : "";
    liveDrawerUsersMarkup = usersMarkup;
  }

  const query = byId("liveSearch").value.trim().toLocaleLowerCase("zh-CN");
  const selectedUser = filter.value;
  const matches = rows.filter(row => {
    const fields = [row.userName, row.title, row.seriesName, row.device, row.client, row.playbackCity];
    return (!selectedUser || (row.userId || row.userName || "") === selectedUser) &&
      (!query || fields.some(value => String(value || "").toLocaleLowerCase("zh-CN").includes(query)));
  });
  const matchedGroups = liveDrawerGroupRows(matches);
  const markup = matchedGroups.map(group => {
    const items = group.rows.map(liveDrawerSession).join("");
    return `<section class="live-user-group">
      <div class="live-group-heading">
        ${userAvatar(group.name, group.userId)}
        <span class="live-group-name">${escape(group.name)}</span>
        <span class="live-group-count">${group.rows.length} 个会话</span>
      </div>
      <ul class="live-session-list">${items}</ul>
    </section>`;
  }).join("");
  byId("liveResultCount").textContent = `显示 ${matches.length} / ${rows.length} 个会话`;
  byId("liveDrawerEmpty").hidden = matches.length > 0;

  if (markup !== liveDrawerMarkup) {
    const list = byId("liveDrawerList");
    const scrollTop = list.scrollTop;
    const focusedId = list.contains(document.activeElement) ? document.activeElement.dataset.record : "";
    if (seen) for (const cover of list.querySelectorAll("[data-hydrated]")) seen.unobserve(cover);
    list.innerHTML = markup;
    list.scrollTop = Math.min(scrollTop, list.scrollHeight);
    liveDrawerMarkup = markup;
    hydrate(list);
    if (focusedId) [...list.querySelectorAll("[data-record]")]
      .find(row => row.dataset.record === focusedId)?.focus({ preventScroll: true });
  }
}

function openLiveDrawer() {
  const dialog = byId("liveSessions");
  if (!liveShown.size) return;
  byId("liveSearch").value = "";
  byId("liveUserFilter").value = "";
  liveDrawerMarkup = "";
  dialog.showModal();
  renderLiveDrawer();
  requestAnimationFrame(() => byId("liveSearch").focus({ preventScroll: true }));
}

compactLive.addEventListener("change", () => renderLiveList());
byId("liveToggle").onclick = openLiveDrawer;
byId("closeLiveDrawer").onclick = () => byId("liveSessions").close();
byId("liveSearch").oninput = renderLiveDrawer;
byId("liveUserFilter").onchange = renderLiveDrawer;
byId("liveDrawerList").onclick = event => {
  const row = event.target.closest("[data-record]");
  if (row && liveShown.has(row.dataset.record)) detail(liveShown.get(row.dataset.record));
};
byId("liveSessions").addEventListener("close", event => {
  const toggle = byId("liveToggle");
  const focused = document.activeElement;
  if (focused !== document.body && focused !== toggle && !event.currentTarget.contains(focused)) return;
  (toggle.hidden ? byId("liveHeading") : toggle).focus({ preventScroll: true });
});

async function refreshLive() {
  if (state.screen !== "overview" || document.visibilityState !== "visible") return;
  const user = state.user;
  if (liveRequest && !liveRequest.signal.aborted && liveUser === user) return;
  liveRequest?.abort();
  const request = liveRequest = new AbortController();
  if (liveUser !== user) showLive([], "正在读取播放状态…");
  liveUser = user;
  try {
    const params = new URLSearchParams(user ? { user } : {});
    const data = await json(`${base}/active?${params}`, request.signal);
    if (request.signal.aborted || state.screen !== "overview" || state.user !== user) return;
    const rows = data.rows || [];
    const changed = rows.length !== liveShown.size || rows.some(row => !liveShown.has(row.id));
    showLive(rows);
    if (changed && state.rendered.has("overview")) refreshVisible();
  } catch {
    if (!request.signal.aborted && state.screen === "overview" && state.user === user) {
      showLive([...liveShown.values()], "播放状态暂未更新");
    }
  } finally {
    if (liveRequest === request) liveRequest = null;
  }
}

function renderOverview(data) {
  const recent = (data.recent || []).slice(0, matchMedia("(max-width: 580px)").matches ? 3 : 5);
  shown = new Map(recent.map(record => [record.id, record]));
  const list = byId("recent");
  replaceArtList(list, recent.map(record => filmRow(record, true)).join("") || '<p class="no-recent">这段时间还没有历史播放记录。</p>');
  hydrate(list);
  const stat = data.stats;
  const seconds = stat.totalSeconds || 0;
  const [elapsed, unit] = seconds < 60 ? [seconds, "秒"]
    : seconds < 3600 ? [Math.floor(seconds / 60), "分钟"] : [seconds / 3600, "小时"];
  const values = [["播放次数", stat.plays, "次"], ["会话时长", elapsed, unit], ["观看内容", stat.titles, "部 / 集"], ["已看完", stat.finished, "次"]];
  byId("stats").innerHTML = values.map(([label, value, unit]) =>
    `<div><dt>${label}</dt><dd><strong>${number.format(value || 0)}</strong> <span>${unit}</span></dd></div>`).join("");
  chart(data.daily || []);
}

function renderRecords(data) {
  const rows = data.rows || [];
  shown = new Map(rows.map(record => [record.id, record]));
  state.page = data.page || 1;
  state.pages = data.pages || 1;
  byId("total").textContent = `共 ${number.format(data.total || 0)} 条记录`;
  let previous = "";
  replaceArtList(byId("timeline"), rows.map(record => {
    const date = fmtDate(record.startedAt, "day");
    const heading = date === previous ? "" : `<h2 class="timeline-date">${date}</h2>`;
    previous = date;
    return heading + filmRow(record, false);
  }).join(""));
  const filtered = Object.values(state.filters).some(Boolean);
  byId("noRecords").hidden = !!rows.length;
  byId("noRecordsHint").textContent = filtered ? "试试其他关键词或筛选条件。" : "新的观看记录会出现在这里。";
  const reset = byId("emptyReset");
  reset.hidden = !filtered;
  reset.textContent = state.filters.q ? "清除关键词" : "清除筛选";
  reset.onclick = state.filters.q ? clearKeyword : resetFilters;
  byId("pages").hidden = state.pages < 2;
  byId("pageNumber").textContent = `${state.page} / ${state.pages}`;
  byId("previous").disabled = state.page <= 1;
  byId("next").disabled = state.page >= state.pages;
  hydrate(byId("timeline"));
}

const accountPeriods = { traf_1d: "近 24 小时", traf_30d: "近 30 天" };
const accountTraffic = { period: "traf_1d", sort: "usage-desc", data: null };
const accountNames = new Intl.Collator("zh-CN", { numeric: true });
const accountNumbers = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });
const accountStamp = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });

function accountAmount(mb) {
  if (typeof mb !== "number" || !Number.isFinite(mb) || mb < 0) return "暂无数据";
  const [value, unit] = mb >= 1024 ** 2 ? [mb / 1024 ** 2, "TB"]
    : mb >= 1024 ? [mb / 1024, "GB"] : [mb, "MB"];
  return value > 0 && value < .01 ? "<0.01 MB" : `${accountNumbers.format(value)} ${unit}`;
}

function accountRows() {
  return accountTraffic.data?.users || [];
}

function renderAccountTraffic() {
  const data = accountTraffic.data;
  if (!data) return;
  const query = byId("trafficQuery").value.trim().toLocaleLowerCase("zh-CN");
  const rows = accountRows().map(user => {
    const value = user.stats?.[accountTraffic.period];
    return { ...user, amount: Number.isFinite(value) && value >= 0 ? value : null };
  });
  const reported = rows.filter(row => row.amount !== null);
  const sum = reported.reduce((total, row) => total + row.amount, 0);
  const peak = reported.reduce((max, row) => Math.max(max, row.amount), 0);
  byId("trafficTotal").textContent = reported.length ? accountAmount(sum) : "—";
  byId("trafficCoverage").textContent = `${number.format(reported.length)} / ${number.format(Math.max(rows.length, data.total || 0))} 个`;
  const shown = rows.filter(row => row.username.toLocaleLowerCase("zh-CN").includes(query))
    .sort((a, b) => {
      if (accountTraffic.sort === "name") return accountNames.compare(a.username, b.username);
      if (a.amount === null) return b.amount === null ? accountNames.compare(a.username, b.username) : 1;
      if (b.amount === null) return -1;
      const direction = accountTraffic.sort === "usage-asc" ? 1 : -1;
      return direction * (a.amount - b.amount) || accountNames.compare(a.username, b.username);
    });
  const list = byId("trafficRows");
  const focused = list.contains(document.activeElement) ? document.activeElement.dataset.account : null;
  list.innerHTML = shown.map(row => `<tr>
    <th scope="row"><button class="inline-link usage-account user-identity" type="button" data-account="${escape(row.username)}">${nextEmbyAvatar(row.username, row.emby_id, row.avatar_version)}<span>${escape(row.username)}</span></button></th>
    <td class="usage-comparison">${row.amount !== null && peak > 0 ? `<meter class="usage-meter" aria-hidden="true" min="0" max="${peak}" value="${row.amount}"></meter>` : ""}</td>
    <td class="usage-value${row.amount === null ? " muted" : ""}">${escape(accountAmount(row.amount))}</td></tr>`).join("");
  if (focused) Array.from(list.querySelectorAll("button")).find(button => button.dataset.account === focused)?.focus({ preventScroll: true });
  const empty = byId("trafficEmptyList");
  empty.hidden = shown.length > 0;
  empty.textContent = query ? "没有找到匹配的账号。" : "当前没有账号记录。";
  hydrateUserAvatars(list);
}

function trafficNotice(text) {
  const notice = byId("trafficReadNotice");
  notice.textContent = text;
  notice.hidden = !text;
}

async function loadAccountTraffic(signal) {
  const { data: status } = await json(`${base}/agent-api/status`, signal);
  if (signal.aborted) return;
  if (!status?.adminConfigured) {
    accountTraffic.data = null;
    byId("trafficRows").replaceChildren();
    byId("trafficTotal").textContent = byId("trafficCoverage").textContent = "—";
    byId("trafficEmptyList").hidden = true;
    byId("accountTrafficTime").hidden = true;
    byId("accountTrafficTime").removeAttribute("datetime");
    trafficNotice("在观影足迹的插件设置中填写 NextEmby 服务地址、管理员用户名和密码，再点刷新。");
    return;
  }
  const { data } = await json(`${base}/agent-api/users-list`, signal, 14000);
  if (signal.aborted) return;
  if (!Array.isArray(data?.users)) throw new Error("无法读取 NextEmby 账号清单。");
  if (data.trafficAvailable !== true) {
    const hasPreviousResult = Boolean(byId("accountTrafficTime").dateTime);
    if (!hasPreviousResult) {
      accountTraffic.data = { users: data.users.map(user => ({ ...user, stats: {} })), total: data.total };
      renderAccountTraffic();
    }
    trafficNotice(hasPreviousResult
      ? "暂时无法读取 NextEmby 流量统计，当前显示上次成功读取的结果。"
      : "暂时无法读取 NextEmby 流量统计，请刷新重试。");
    return;
  }
  accountTraffic.data = data;
  renderAccountTraffic();
  trafficNotice(data.total > data.users.length
    ? `已读取 ${number.format(data.users.length)} / ${number.format(data.total)} 个账号，合计包含已读取且有数据的账号。` : "");
  const stamp = byId("accountTrafficTime");
  const now = new Date();
  stamp.dateTime = now.toISOString();
  stamp.textContent = `上次成功读取 ${accountStamp.format(now)}`;
  stamp.hidden = false;
}

function showAccountProfile(username) {
  const user = accountRows().find(account => account.username === username);
  if (!user) return;
  byId("trafficProfileTitle").innerHTML = `${nextEmbyAvatar(user.username, user.emby_id, user.avatar_version)}<span>${escape(user.username)}</span>`;
  byId("trafficProfileRemark").textContent = user.remark || "";
  byId("trafficProfileRemark").hidden = !user.remark;
  const rows = Object.entries(accountPeriods).map(([key, label]) => [label, accountAmount(user.stats?.[key])]);
  if (user.expiry_date) rows.push(["到期日", user.expiry_date]);
  byId("trafficProfileFields").innerHTML = rows.map(([label, value]) =>
    `<div><dt>${label}</dt><dd>${escape(value)}</dd></div>`).join("");
  byId("trafficProfile").showModal();
  hydrateUserAvatars(byId("trafficProfile"));
  byId("trafficProfile").querySelector(".traffic-profile-content").scrollTop = 0;
}

let current, lastResponse, lastUsers;
async function load({ background = false } = {}) {
  if (background && current) return;
  current?.abort();
  const request = current = new AbortController();
  const screen = state.screen;
  const params = new URLSearchParams();
  if (screen !== "accountTraffic" && state.user) params.set("user", state.user);
  if (screen === "overview") params.set("days", state.days);
  else if (screen === "records") {
    for (const [key, value] of Object.entries(state.filters)) if (value) params.set(key, value);
    params.set("page", state.page);
  }
  if (!background) {
    byId("error").hidden = true;
    byId("loading").textContent = screen === "accountTraffic" ? "正在读取 NextEmby 账号流量…" : "正在读取观看记录…";
    byId("loading").hidden = state.rendered.has(screen);
    byId("refresh").disabled = true;
    byId("main").setAttribute("aria-busy", "true");
  }
  try {
    if (screen === "accountTraffic") {
      await loadAccountTraffic(request.signal);
      if (request.signal.aborted) return;
      byId(screen).hidden = false;
      state.rendered.add(screen);
      return;
    }
    const data = await json(`${base}/${screen}?${params}`, request.signal);
    if (request.signal.aborted) return;
    if (!background || !byId("detail").open) {
      const signature = JSON.stringify([screen, data]);
      if (!background || signature !== lastResponse) {
        state.nextEmbyConfigured = !!data.nextEmbyConfigured;
        try { new Intl.DateTimeFormat("zh-CN", { timeZone: data.timeZone }); state.zone = data.timeZone || "UTC"; }
        catch { state.zone = "UTC"; }
        const users = data.users || [];
        const userSignature = JSON.stringify([state.user, users]);
        if (!background || userSignature !== lastUsers) {
          byId("user").replaceChildren(new Option("全部用户", ""), ...users.map(user => new Option(user.name || user.id, user.id)));
          if (state.user && !users.some(user => user.id === state.user)) byId("user").add(new Option("所选用户", state.user));
          byId("user").value = state.user;
          lastUsers = userSignature;
        }
        if (screen === "overview") renderOverview(data);
        else renderRecords(data);
        byId(screen).hidden = false;
        state.rendered.add(screen);
        lastResponse = signature;
      }
    }
    const now = new Date();
    if (byId("connection").textContent !== "已同步") byId("connection").textContent = "已同步";
    byId("updated").textContent = fmtDate(now, "clock");
    if (data.version) byId("version").textContent = `v${data.version}`;
  } catch (error) {
    if (request.signal.aborted) return;
    if (screen === "accountTraffic" && accountTraffic.data) {
      trafficNotice(byId("accountTrafficTime").dateTime
        ? "读取失败，当前显示上次成功读取的结果。请刷新重试。"
        : "暂时无法读取 NextEmby 流量统计，请刷新重试。");
      return;
    }
    if (!background) {
      byId("errorText").textContent = error.name === "TimeoutError" ? "读取超时，请重试。" : error.message;
      byId("error").hidden = false;
    }
    if (byId("connection").textContent !== "读取失败") byId("connection").textContent = "读取失败";
  } finally {
    if (current === request) {
      current = null;
      if (!background) {
        byId("loading").hidden = true;
        byId("refresh").disabled = false;
        byId("main").setAttribute("aria-busy", "false");
      }
    }
  }
}

function showScreen(screen) {
  for (const name of Object.keys(screens)) {
    byId(name).hidden = name !== screen || !state.rendered.has(name);
    byId(name + "Tab").setAttribute("aria-pressed", String(name === screen));
  }
  byId("range").hidden = screen !== "overview";
  byId("journalScope").hidden = screen === "accountTraffic";
  byId("accountTrafficSource").hidden = screen !== "accountTraffic";
  byId("accountTrafficTime").hidden = screen !== "accountTraffic" || !byId("accountTrafficTime").dateTime;
  byId("journalFooter").hidden = screen === "accountTraffic";
  byId("pageTitle").textContent = screens[screen];
}

function navigate(screen) {
  state.screen = screen;
  showScreen(screen);
  window.scrollTo(0, 0);
  if (screen === "overview") refreshLive();
  else liveRequest?.abort();
  return load();
}

let detailRequest;
function detailMarkup(record, media, unavailable) {
  const title = media?.name || record.title || "未命名内容";
  const tags = [kinds[media?.type || record.kind] || "视频", media?.year, media?.seriesName,
    media?.seasonNumber != null && media?.episodeNumber != null ? `S${media.seasonNumber} E${media.episodeNumber}` : ""].filter(Boolean);
  const userName = record.userName || record.userId || "未知用户";
  const fields = [["播放设备", [record.device, record.client].filter(Boolean).join(" · ")],
    ["播放时间", `${fmtDate(record.startedAt, "day")} ${fmtDate(record.startedAt, "clock")}`],
    ["片长", media?.runtimeTicks > 0 ? duration(media.runtimeTicks / 1e7) : ""], ["会话时长", duration(record.durationSeconds)]].filter(([, value]) => value);
  const network = playbackNetwork(record);
  const traffic = playbackTrafficText(record);
  const showTraffic = traffic && (state.nextEmbyConfigured || record.trafficStatus || record.trafficEstimateMB || network.length);
  const trafficField = showTraffic ? `<div><dt>本次流量（估算）</dt><dd id="detailTraffic" aria-live="polite">${escape(traffic)}</dd></div>` : "";
  const status = record.state === "stopped" ? "已结束 · 未看完" : states[record.state];
  const fieldMarkup = entries => entries.map(([label, value]) => `<div><dt>${label}</dt><dd>${escape(value)}</dd></div>`).join("");
  return `<div class="detail-hero">${artwork(record)}<div><h2 id="detailTitle">${escape(title)}</h2>
    <p class="muted">${escape(tags.join(" · "))}</p>${media?.originalTitle && media.originalTitle !== title ? `<p class="original">${escape(media.originalTitle)}</p>` : ""}</div></div>
    <p class="playback"><span>${status || "—"}</span>${progressMarkup(record)}</p>
    ${network.length || showTraffic ? `<section class="detail-network" aria-labelledby="detailNetworkTitle"><h3 id="detailNetworkTitle">NextEmby 播放信息</h3><dl class="detail-fields">${fieldMarkup(network)}${trafficField}</dl></section>` : ""}
    <dl class="detail-fields"><div><dt>观看用户</dt><dd><span class="user-identity detail-user">${userAvatar(userName, record.userId)}<span>${escape(userName)}</span></span></dd></div>${fieldMarkup(fields)}</dl>
    ${media?.overview?.trim() ? `<details class="detail-synopsis"><summary>剧情简介</summary><p class="synopsis">${escape(media.overview)}</p></details>` : ""}
    ${unavailable ? '<p class="detail-note">暂时无法读取媒体资料，当前显示播放时保存的信息。</p>' : ""}`;
}

function nativeDetails(item) {
  return { hostId: String(item.Id || ""), name: item.Name, originalTitle: item.OriginalTitle, type: item.Type,
    year: item.ProductionYear, seriesName: item.SeriesName, seasonNumber: item.ParentIndexNumber,
    episodeNumber: item.IndexNumber, runtimeTicks: item.RunTimeTicks, overview: item.Overview };
}

async function refreshDetailTraffic(record, signal) {
  const id = pathID(record.id);
  if (!id) return;
  while (!signal.aborted && record.trafficStatus === "pending") {
    if (document.visibilityState === "visible" && byId("detail").open) {
      const latest = await json(`${base}/records/${id}/traffic`, signal).catch(() => null);
      if (signal.aborted) return;
      if (latest) {
        Object.assign(record, latest);
        const value = byId("detailTraffic");
        const text = playbackTrafficText(record);
        if (value && value.textContent !== text) value.textContent = text;
        if (record.trafficStatus !== "pending") return;
      }
    }
    await new Promise(resolve => setTimeout(resolve, 5000));
  }
}

async function detail(record) {
  const dialog = byId("detail");
  const content = byId("detailContent");
  detailRequest?.abort();
  const request = detailRequest = new AbortController();
  record = { ...record };
  const mediaLink = byId("openMedia");
  const draw = (media, unavailable = false) => {
    content.innerHTML = detailMarkup(record, media, unavailable);
    const mediaPath = pathID(media?.hostId);
    mediaLink.hidden = !mediaPath;
    if (mediaPath) mediaLink.setAttribute("href", `/item/${mediaPath}`);
    else mediaLink.removeAttribute("href");
    byId("itemHistory").onclick = () => {
      dialog.close();
      byId("searchForm").reset();
      byId("filters").reset();
      state.filters = { item: record.itemId };
      state.page = 1;
      state.itemName = media?.name || record.title || "所选内容";
      filterSummary();
      navigate("records");
      byId("main").focus();
    };
    hydrate(dialog);
  };
  draw(null);
  content.scrollTop = 0;
  if (!dialog.open) dialog.showModal();
  if (record.trafficStatus === "pending") refreshDetailTraffic(record, request.signal);
  const native = await catalogItem(record.itemId);
  if (request.signal.aborted) return;
  if (native) { draw(nativeDetails(native)); return; }
  const id = pathID(record.itemId);
  const sdk = id ? await json(`${base}/media/${id}`, request.signal).catch(() => null) : null;
  if (!request.signal.aborted) draw(sdk?.available ? sdk.item : null, !sdk?.available);
}

function filterSummary() {
  const total = ["kind", "status"].filter(key => state.filters[key]).length + Number(!!(state.filters.from || state.filters.to));
  byId("filterCount").hidden = !total;
  byId("filterCount").textContent = String(total);
  byId("itemFilter").hidden = !state.filters.item;
  byId("itemFilter").textContent = state.filters.item ? `${state.itemName} ×` : "";
  byId("itemFilter").setAttribute("aria-label", "清除影片筛选");
  const sameDay = state.filters.from && state.filters.from === state.filters.to;
  byId("dateFilter").hidden = !sameDay;
  const date = sameDay ? calendarLabel.format(new Date(state.filters.from)) : "";
  byId("dateFilter").textContent = date ? `${date} ×` : "";
  byId("dateFilter").setAttribute("aria-label", date ? `清除 ${date} 的筛选` : "清除日期筛选");
}
function clearKeyword() {
  delete state.filters.q;
  byId("query").value = "";
  byId("query").focus();
  state.page = 1;
  load();
}

function resetFilters() {
  byId("to").setCustomValidity("");
  byId("filters").reset();
  byId("searchForm").reset();
  state.filters = {};
  state.page = 1;
  filterSummary();
  if (document.activeElement === byId("emptyReset")) byId("filterToggle").focus();
  load();
}

function saveJournalReturn(event) {
  if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  const { screen, days, user, page, filters, itemName } = state;
  const snapshot = { screen, days, user, page, filters, itemName, trendMetric, pickedTrendDate,
    trafficPeriod: accountTraffic.period, trafficSort: accountTraffic.sort, trafficQuery: byId("trafficQuery").value,
    filtersOpen: !byId("filters").hidden, scrollY: window.scrollY };
  try { sessionStorage.setItem(returnKey, JSON.stringify(snapshot)); } catch {}
  try { history.replaceState({ ...history.state, [returnKey]: snapshot }, ""); } catch {}
}

function restoreJournalReturn() {
  const fromManager = new URL(location.href).searchParams.get("return") === "nextemby";
  let snapshot;
  if (performance.getEntriesByType("navigation")[0]?.type === "back_forward") {
    snapshot = history.state?.[returnKey];
  }
  if (!snapshot && fromManager) {
    try {
      snapshot = JSON.parse(sessionStorage.getItem(returnKey));
      sessionStorage.removeItem(returnKey);
    } catch {}
  }
  if (!snapshot || typeof snapshot !== "object") return;

  const id = value => typeof value === "string" && /^[a-zA-Z0-9_-]{1,160}$/.test(value) ? value : "";
  const date = value => typeof value === "string" && /^\d{4}-\d{2}-\d{2}$/.test(value) &&
    Number.isFinite(Date.parse(value)) ? value : "";
  state.screen = Object.hasOwn(screens, snapshot.screen) ? snapshot.screen : "overview";
  state.days = [7, 30, 90].includes(snapshot.days) ? snapshot.days : 30;
  state.user = id(snapshot.user);
  state.page = Number.isSafeInteger(snapshot.page) && snapshot.page > 0 ? snapshot.page : 1;
  const saved = snapshot.filters || {};
  byId("query").value = typeof saved.q === "string" ? saved.q.slice(0, 150) : "";
  byId("kind").value = typeof saved.kind === "string" ? saved.kind : "";
  byId("status").value = typeof saved.status === "string" ? saved.status : "";
  byId("from").value = date(saved.from);
  byId("to").value = date(saved.to);
  if (byId("from").value && byId("to").value && byId("from").value > byId("to").value) byId("to").value = "";
  state.filters = { q: byId("query").value, kind: byId("kind").value, status: byId("status").value,
    from: byId("from").value, to: byId("to").value, item: id(saved.item) };
  state.itemName = typeof snapshot.itemName === "string" ? snapshot.itemName : "所选内容";
  byId("filters").hidden = snapshot.filtersOpen !== true;
  byId("filterToggle").setAttribute("aria-expanded", String(!byId("filters").hidden));
  filterSummary();
  for (const button of byId("range").querySelectorAll("button")) {
    button.setAttribute("aria-pressed", String(Number(button.dataset.days) === state.days));
  }
  trendMetric = snapshot.trendMetric === "traffic" ? "traffic" : "duration";
  pickedTrendDate = date(snapshot.pickedTrendDate);
  for (const button of byId("chartMetric").querySelectorAll("button")) {
    button.setAttribute("aria-pressed", String(button.dataset.metric === trendMetric));
  }
  accountTraffic.period = Object.hasOwn(accountPeriods, snapshot.trafficPeriod) ? snapshot.trafficPeriod : "traf_1d";
  accountTraffic.sort = ["usage-desc", "usage-asc", "name"].includes(snapshot.trafficSort) ? snapshot.trafficSort : "usage-desc";
  byId("trafficQuery").value = typeof snapshot.trafficQuery === "string" ? snapshot.trafficQuery.slice(0, 150) : "";
  byId("trafficSort").value = accountTraffic.sort;
  for (const button of byId("trafficPeriod").querySelectorAll("button")) {
    button.setAttribute("aria-pressed", String(button.dataset.period === accountTraffic.period));
  }
  showScreen(state.screen);
  return Number.isFinite(snapshot.scrollY) && snapshot.scrollY > 0 ? snapshot.scrollY : 0;
}

function bind() {
  byId("skip").href = `${location.pathname}${location.search}#main`;
  document.querySelector(".agent-entry").addEventListener("click", saveJournalReturn);
  window.journalTheme.sync();
  byId("theme").onclick = window.journalTheme.toggle;
  byId("theme").addEventListener("click", () => requestAnimationFrame(drawTrafficLine));
  new ResizeObserver(drawTrafficLine).observe(byId("chart"));
  const phoneOverview = matchMedia("(max-width: 580px)");
  let liveCollapseWasChanged = false;
  const setLiveExpanded = expanded => {
    const panel = document.querySelector(".live-panel");
    panel.toggleAttribute("data-live-expanded", expanded);
    byId("liveCollapse").setAttribute("aria-expanded", String(expanded));
    byId("liveCollapse").textContent = expanded ? "收起" : "展开";
    byId("liveCollapse").setAttribute("aria-label", `${expanded ? "收起" : "展开"}当前观看列表`);
  };
  setLiveExpanded(!phoneOverview.matches);
  phoneOverview.addEventListener("change", event => {
    if (!liveCollapseWasChanged) setLiveExpanded(!event.matches);
    if (state.screen === "overview" && state.rendered.has("overview")) {
      load();
      refreshLive();
    }
  });
  byId("liveCollapse").onclick = () => {
    liveCollapseWasChanged = true;
    setLiveExpanded(byId("liveCollapse").getAttribute("aria-expanded") !== "true");
  };
  const dateControl = byId("chartDateControl");
  const dateInput = byId("chartDate");
  const trendCaption = byId("chartHint").parentElement;
  const placeDateControl = () => {
    const before = phoneOverview.matches ? byId("dayRecords") : trendCaption;
    if (dateControl.nextElementSibling === before) return;
    const focused = document.activeElement === dateInput;
    before.before(dateControl);
    if (focused) dateInput.focus({ preventScroll: true });
  };
  placeDateControl();
  phoneOverview.addEventListener("change", placeDateControl);
  byId("chartMetric").onclick = event => {
    const button = event.target.closest("[data-metric]");
    if (!button || button.dataset.metric === trendMetric) return;
    trendMetric = button.dataset.metric;
    for (const item of byId("chartMetric").querySelectorAll("button")) {
      item.setAttribute("aria-pressed", String(item === button));
    }
    chart(trendDays);
  };
  const refresh = () => { viewer = null; catalog.clear(); load(); refreshLive(); };
  byId("refresh").onclick = byId("retry").onclick = refresh;
  byId("overviewTab").onclick = () => navigate("overview");
  byId("recordsTab").onclick = byId("more").onclick = () => navigate("records");
  byId("accountTrafficTab").onclick = () => navigate("accountTraffic");
  byId("viewAccountTraffic").onclick = () => {
    navigate("accountTraffic");
    byId("pageTitle").focus();
  };
  byId("trafficPeriod").onclick = event => {
    const period = event.target.closest("[data-period]")?.dataset.period;
    if (!period || period === accountTraffic.period) return;
    accountTraffic.period = period;
    for (const button of byId("trafficPeriod").querySelectorAll("button")) {
      button.setAttribute("aria-pressed", String(button.dataset.period === period));
    }
    renderAccountTraffic();
  };
  byId("trafficQuery").oninput = renderAccountTraffic;
  byId("trafficSort").onchange = event => {
    accountTraffic.sort = event.target.value;
    renderAccountTraffic();
  };
  byId("trafficRows").onclick = event => {
    const username = event.target.closest("[data-account]")?.dataset.account;
    if (username) showAccountProfile(username);
  };
  byId("closeTrafficProfile").onclick = () => byId("trafficProfile").close();
  byId("trafficProfile").addEventListener("click", event => {
    if (event.target === event.currentTarget) event.currentTarget.close();
  });
  byId("user").onchange = event => { state.user = event.target.value; state.page = 1; load(); refreshLive(); };
  byId("range").onclick = event => {
    const selected = event.target.closest("[data-days]");
    if (!selected) return;
    state.days = Number(selected.dataset.days);
    for (const button of byId("range").querySelectorAll("button")) button.setAttribute("aria-pressed", String(button === selected));
    load();
  };
  byId("searchForm").onsubmit = event => { event.preventDefault(); state.filters.q = byId("query").value.trim(); state.page = 1; load(); };
  byId("filterToggle").onclick = () => {
    const open = byId("filters").hidden;
    byId("filters").hidden = !open;
    byId("filterToggle").setAttribute("aria-expanded", String(open));
  };
  byId("filters").onsubmit = event => {
    event.preventDefault();
    const from = byId("from").value, to = byId("to").value;
    if (from && to && from > to) {
      byId("to").setCustomValidity("结束日期不能早于起始日期。");
      byId("to").reportValidity();
      return;
    }
    Object.assign(state.filters, { kind: byId("kind").value, status: byId("status").value, from, to });
    state.page = 1;
    filterSummary();
    load();
  };
  for (const id of ["from", "to"]) byId(id).oninput = () => byId("to").setCustomValidity("");
  byId("clearFilters").onclick = resetFilters;
  byId("itemFilter").onclick = () => { delete state.filters.item; state.page = 1; filterSummary(); load(); };
  byId("dateFilter").onclick = () => {
    delete state.filters.from;
    delete state.filters.to;
    byId("from").value = byId("to").value = "";
    byId("to").setCustomValidity("");
    state.page = 1;
    filterSummary();
    load();
    byId("filterToggle").focus();
  };
  byId("previous").onclick = () => { if (state.page > 1) { state.page--; load(); window.scrollTo(0, 0); } };
  byId("next").onclick = () => { if (state.page < state.pages) { state.page++; load(); window.scrollTo(0, 0); } };
  byId("main").onclick = event => {
    const row = event.target.closest("[data-record]");
    if (!row) return;
    const records = byId("activeRows").contains(row) ? liveShown : shown;
    if (records.has(row.dataset.record)) detail(records.get(row.dataset.record));
  };
  byId("closeDetail").onclick = () => byId("detail").close();
  byId("detail").addEventListener("close", () => {
    detailRequest?.abort();
    refreshVisible();
  });
  byId("detail").addEventListener("click", event => { if (event.target === byId("detail")) byId("detail").close(); });
}

function refreshVisible() {
  if (state.screen !== "accountTraffic" && document.visibilityState === "visible" && state.rendered.has(state.screen) &&
    byId("error").hidden && !byId("detail").open && document.activeElement !== byId("user")) {
    load({ background: true });
  }
}
bind();
const returnScroll = restoreJournalReturn();
Promise.all([load(), refreshLive()]).then(() => {
  if (returnScroll && window.scrollY === 0) window.scrollTo(0, returnScroll);
});
setInterval(refreshLive, 3_000);
setInterval(refreshVisible, 15_000);
function refreshOnReturn() {
  refreshLive();
  refreshVisible();
}
document.addEventListener("visibilitychange", refreshOnReturn);
window.addEventListener("focus", refreshOnReturn);
