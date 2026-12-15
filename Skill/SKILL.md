---
name: skill
description: 为 NovaEmby 开发、检查或发布功能插件与网页皮肤。用于选择宿主能力、编写 manifest、搭建插件页面、打包安装和定位协议或授权问题。
---

# Skill

先确认目标 NovaEmby 版本。核对[插件开发教程](../docs/插件开发教程.md)或[皮肤开发教程](../docs/皮肤开发教程.md)中的能力和版本要求。如果安装后的目录只有 `SKILL.md`，从[官方插件仓库](https://github.com/Mzxya/novaemby-plugins)读取同名教程和示例文件。

## 功能插件

1. 从 [`plugins/hello`](../plugins/hello) 选最小可运行的示例，在 `plugins/<id>/` 声明实际用到的配置、事件、路由、元数据和计划任务。以 [`sdk`](../sdk) 的字段和回调为准，保留 `protocol: 1` 并填写经过验证的 `minServerVersion`。带页面或长期存储的插件参考 [`playback-history`](../plugins/playback-history)。
2. 明确每条路由的 `auth`。插件请求使用宿主提供的 `Request.User`，管理页面的写请求使用宿主的 CSRF。根据教程核对订阅清单和可选事件字段。插件依赖新版字段时，用对应的最低宿主版本验证。日志与示例使用合成数据。长期数据写 `Host.DataDir()`，检查重启和升级能恢复。
3. 运行 `go test ./...`、`go run ./tools/mkrepo check -plugin plugins/<id>` 和 `go run ./tools/mkrepo build -plugin plugins/<id>`。在对应版本的测试实例安装 ZIP，验证启停、配置和实际权限，再提升 manifest 版本并按仓库流程发布。

插件或外部集成需要通过 HTTP 查条目、统计或通知入库时，读取[插件开发教程第 5.1 节](../docs/插件开发教程.md#51-调用宿主的-emby-接口)核对宿主 Emby 行为。按目标版本验证返回字段、分页和鉴权。面向用户的媒体库入口使用 `Views`，服务端 API Key 放在 `secret` 配置中。功能插件继续使用协议 1。

按用户隐藏库时，先区分 `MyMediaExcludes`、首页栏目排除和库访问权限，再按教程选库 `Id` 或 `Guid`。通过宿主 Emby 接口按模板建号、改密或配置策略时，核对 0.17.77 起的[用户管理规则](../docs/插件开发教程.md#emby-用户管理接口01777-起)（`CopyFromUserId` 仅复制媒体库与播放权限、`NewPw` 必填、表单体及删片目录 `Guid`）。涉及字幕筛选、选轨协商、上传或字幕权限策略时，核对 0.17.78 起的[字幕与选轨接口](../docs/插件开发教程.md#emby-字幕与选轨接口01778-起)。涉及删除媒体库、移除路径、批量删除、批量 `DeleteInfo` 或多版本单删时，核对 0.17.79 起的[删除条目与媒体库接口](../docs/插件开发教程.md#emby-删除条目与媒体库接口01779-起)。涉及通知整理工具按目录刷新 `POST /emby/Items/{folderId}/Refresh` 时，核对 0.17.81 起的[目录刷新接口](../docs/插件开发教程.md#emby-目录刷新接口01781-起)。涉及按 TMDB/IMDb ID 搜索、演职员/标签收藏持久化、`/Devices`、`/Sessions`、`/Sessions/PlayQueue`、`UserPolicy` 设备白名单或第三方多版本深度删除/多线路会话开关时，核对 0.17.82 起的[搜索、收藏、设备与会话接口](../docs/插件开发教程.md#emby-搜索收藏设备会话与多版本删除接口01782-起)。涉及 Emby 设备名 Query/编码/动态刷新、`/Playback/BitrateTest` 与 `HEAD /Items/{id}/File` 对齐，或服务器上传「启播不限速」（全局/账号/批量及下载/测速/API 密钥开关）时，核对 0.17.83 起的[设备名识别、测速下载与启播不限速接口](../docs/插件开发教程.md#emby-设备名识别测速下载对齐与服务器上传启播不限速01783-起)。涉及 `GET /emby/Sessions` 的 `PlayState.PlaySessionId`、风格/工作室自动 2×2 海报拼图、全类型媒体库片头片尾开关与 200 路径上限，或服务器上传「单账号并发视频流限制」与「启播跨片总上限」时，核对 0.17.88 起的[会话、拼图与并发视频流接口](../docs/插件开发教程.md#emby-会话-playsessionid风格工作室自动海报拼图与服务器上传并发视频流限制01788-起)。需要探测失败明细、豆瓣缓存导入导出/解封、演员头像清理与内置计划任务 `NovaPeopleAvatars`、TheIntroDB 在线片头片尾设置/测试/预检提交与不写回 `-mediainfo.json` 规则、刮削/探测队列明细与批量操作、片头片尾队列清理与 `pauseMarkers` 即时暂停，或 0.17.89 起的 32 位 Emby 令牌复用与 `/Auth/Keys` 明文 Key、全局默认单账号限速 `defaultUserMbps`、豆瓣高阶风控自动暂停、`POST /api/v1/items/delete-preview` 与 `allVersions` 批量深度删除及 `server.cpuPercent` 实时 CPU 占比时，查阅[管理员接口](../docs/插件开发教程.md#52-探测失败明细novaemby-01775-起)、[0.17.80 刮削接口](../docs/插件开发教程.md#53-豆瓣同步缓存与演员头像接口novaemby-01780-起)、[0.17.86 TheIntroDB 片头片尾接口](../docs/插件开发教程.md#54-在线片头片尾库-theintrodbnovaemby-01786-起)、[0.17.88 队列明细与暂停接口](../docs/插件开发教程.md#55-刮削与探测队列明细即时暂停与片头片尾队列清理novaemby-01788-起)与[0.17.89 令牌/限速/批量删除与遥测接口](../docs/插件开发教程.md#56-令牌会话对齐启播防抖全局默认限速豆瓣风控收敛批量删除与遥测接口novaemby-01789-起)、[0.17.90 外挂字幕对齐与显示/皮肤扩展](../docs/插件开发教程.md#57-外挂字幕-emby-对齐媒体摘要字段与显示皮肤扩展novaemby-01790-起)与[0.17.92 用户活跃时间与同名 STRM 保留媒体信息](../docs/插件开发教程.md#58-用户最近活跃时间与同名-strm-保留媒体信息开关novaemby-01792-起)、[0.17.93 内置 MCP 服务与防 Nginx 404 路径别名](../docs/插件开发教程.md#59-内置-mcp-服务与宝塔安全路径别名novaemby-01793-起)并注明目标宿主版本。

## 网页皮肤

1. 按目标宿主版本选示例。0.17.89 起推荐使用**完全解耦的协议 3**，可从[精神框架 · Psycho-Frame Ver.Ka 1.1.0（`gundam-cockpit`）](../skins/gundam-cockpit/skin.json)、[V-Fin 机甲工坊 1.1.0（`vfin-atelier`）](../skins/vfin-atelier/skin.json)或[幕间 2.1.0](../skins/screeningroom/skin.json) / [Atelier 2.0.0](../skins/atelier/skin.json) / [Nightline 2.0.0](../skins/nightline/skin.json)开始（支持 128 KiB 现代作用域 CSS、512 KiB 完整静态 SVG、公开未登录默认皮肤端点及 `homeDeck` / `authLayout` / `hudTop` / `dashboardHero` / `viewportFlanks` 等声明式槽位，修改 `id` 即可独立通过皮肤商店生效，无需改主仓）。旧版协议 1 用 [Atelier 1.0.0 清单](https://github.com/Mzxya/novaemby-plugins/blob/skin-atelier-v1.0.0/skins/atelier/skin.json)。用[皮肤开发教程](../docs/皮肤开发教程.md)核对字段、包格式和最低宿主版本。
2. 编写协议 3 皮肤时，将样式写在 `theme.css`（支持 `skin-asset("xxx.jpg")` 引用包内素材，服务端自动做安全消毒与 `:root[data-web-skin="<id>"]` 作用域隔离），通过 `design.slots` 声明登录页（`split`/`cockpit`）、首页遥测主控台（`homeDeck`，`replaceSpotlight: true` 可替代焦点图）、侧栏与留白挂饰等槽位；侧栏激活项使用 `--n-border-color` 驱动真实超椭圆 SVG 描边避免圆角裁切。全站按钮与分段/下拉控件通过 `--btn-*` / `--seg-*` / `--select-*` 变量定制，「连载中」徽章通过 `.n-continuing-badge` 与 `--continuing-*` 定制，详情页与海报卡片的彩色媒体信息及评分通过 `.n-media-badge[data-badge-kind][data-badge-value]`、`.n-card-item__rating`、`.item--media-badges .item__rating` 与 `--media-badge-*` 变量无侵入定制（以上新样式变量与 `design.heroEmbedded: true` 均自 NovaEmby `0.17.90` 起生效；凡在 `skin.json` 中使用 `design.heroEmbedded` 的皮肤须将 `minServerVersion` 设为 `"0.17.90"`）。
3. 运行 `go run ./tools/mkrepo check -skin skins/<id>` 和 `go run ./tools/mkrepo build -skin skins/<id>`。检查 ZIP 根目录的 `skin.json`，协议 2/3 可包含 `theme.css` 和清单声明的 `assets/` 文件。在已激活的测试实例上传皮肤，验证未登录登录页（设为全站默认时）、桌面与手机的首页和详情、个人选择和卸载回退。皮肤支持明暗切换或动效时，另验两套配色和系统的减少动态效果设置。
4. 发布时提升 `skin.json` 里的版本号。检查仓库清单的 `skins` 条目（支持纯皮肤仓库，`plugins` 可为空数组）、ZIP 下载和校验值，管理员可在「皮肤商店 → 仓库」（0.17.81 起）直接添加仓库并在「皮肤商店」安装或更新。
