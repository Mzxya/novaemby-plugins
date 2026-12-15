# ReelFootprint · 观影足迹

观影足迹是由 [aicf](https://github.com/484198xx) 开发的 NovaEmby 管理员插件。它按账号记录播放历史，展示多人同时观看的进度，并可接入 NextEmby 查看流量与管理服务。

## 功能

- **观看概况**　查看实时播放及暂停会话、每日播放时长和流量趋势。
- **播放时间线**　按用户、片名、类型、日期和播放状态筛选，查看会话详情和完成百分比。
- **账号流量**　按账号查看 NextEmby 的近 24 小时和近 30 天流量汇总。连续追剧时，将该账号的稳定流量增量按各集播放时长与可用码率分配。账号增量无法结算时，可按本次播放的码率和时长换算。
- **NextEmby 管理**　查看服务器资源、会话进度、缓存和账号。支持结束会话、修改备注、批量到期和账号管理，以及网盘检测、密码防护、浏览器访问限制、回源设置和服务维护。

## 安装与配置

需要已激活插件功能的 NovaEmby `0.17.7` 或更新版本，支持 Linux x86_64 和 ARM64。

1. 从[最新发布页](https://github.com/484198xx/novaemby-reelfootprint/releases/latest)下载 `reelfootprint-版本号.zip`，在 NovaEmby 插件管理中使用「上传安装」，并确认第三方安装提示。已安装「观影档案」的用户可直接升级并保留配置和播放记录。
2. 从 NovaEmby 左侧插件菜单打开「观影足迹」。播放记录从插件启用后开始采集。
3. 需要流量和管理功能时，在插件设置中填写 NovaEmby 可访问的 NextEmby 根地址、管理员用户名和密码。仅接入旧版智能体接口时可配置 Agent Key，可用功能取决于密钥的权限。

## 数据与访问范围

插件页面和接口仅对 NovaEmby 管理员开放。播放记录持久化在插件数据目录的 `viewings.json`。媒体信息通过 NovaEmby 的插件接口读取，封面和背景图可从对应媒体所在目录只读获取。配置 NextEmby 后，插件后端访问所填的服务地址，用于读取数据和转发管理员主动发起的操作。

## 界面截图

截图来自本地运行的页面，使用演示账号、会话和流量数据。

| 观看概况 | 账号流量 |
| --- | --- |
| [![观看概况](screenshots/overview-desktop.png)](screenshots/overview-desktop.png) | [![账号流量](screenshots/account-traffic-desktop.png)](screenshots/account-traffic-desktop.png) |

[手机端观看概况](screenshots/overview-mobile.png) · [每日播放流量](screenshots/playback-traffic-desktop.png) · [手机端 NextEmby 管理](screenshots/nextemby-mobile.png)
