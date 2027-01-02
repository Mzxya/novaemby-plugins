package main

import (
	"context"
	"embed"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

//go:embed assets/*
var assetsFS embed.FS

type app struct {
	repo       *Repo
	users      *userCache
	tracker    *playbackTracker
	zone       *time.Location
	dataDir    string
	serverName string
	version    string
	httpClient *http.Client
}

func resolveZone(raw string) *time.Location {
	if s := strings.TrimSpace(raw); s != "" {
		if loc, err := time.LoadLocation(s); err == nil {
			return loc
		}
	}
	return time.Local
}

func (a *app) effectiveRetentionMonths(h *sdk.Host) int {
	ui := a.repo.LoadUISettings(context.Background())
	if ui.MaxDataAgeMonths != 0 {
		return ui.MaxDataAgeMonths
	}
	if h != nil {
		return int(h.Config().Int("maxDataAgeMonths"))
	}
	return 0
}

func (a *app) effectiveIgnoreShorter(h *sdk.Host) int {
	ui := a.repo.LoadUISettings(context.Background())
	if ui.IgnoreShorterThanSec > 0 {
		return ui.IgnoreShorterThanSec
	}
	if h != nil {
		if n := int(h.Config().Int("ignoreShorterThanSec")); n > 0 {
			return n
		}
	}
	return 0
}

func (a *app) effectiveMaxBackups(h *sdk.Host) int {
	ui := a.repo.LoadUISettings(context.Background())
	if ui.MaxBackupFiles > 0 {
		return ui.MaxBackupFiles
	}
	if h != nil {
		if n := int(h.Config().Int("maxBackupFiles")); n > 0 {
			return n
		}
	}
	return 10
}

func (a *app) effectiveBackupOnTrim(h *sdk.Host) bool {
	if h != nil {
		if _, has := h.Config()["backupOnRetentionTrim"]; has {
			return h.Config().Bool("backupOnRetentionTrim")
		}
	}
	return a.repo.LoadUISettings(context.Background()).BackupOnRetentionTrim
}

func (a *app) syncHostConfigToUI(cfg sdk.Config) {
	if a.repo == nil {
		return
	}
	ui := a.repo.LoadUISettings(context.Background())
	changed := false
	if _, ok := cfg["maxDataAgeMonths"]; ok {
		v := int(cfg.Int("maxDataAgeMonths"))
		if ui.MaxDataAgeMonths != v {
			ui.MaxDataAgeMonths = v
			changed = true
		}
	}
	if _, ok := cfg["ignoreShorterThanSec"]; ok {
		v := int(cfg.Int("ignoreShorterThanSec"))
		if ui.IgnoreShorterThanSec != v {
			ui.IgnoreShorterThanSec = v
			changed = true
		}
	}
	if _, ok := cfg["maxBackupFiles"]; ok {
		v := int(cfg.Int("maxBackupFiles"))
		if v > 0 && ui.MaxBackupFiles != v {
			ui.MaxBackupFiles = v
			changed = true
		}
	}
	if _, ok := cfg["backupOnRetentionTrim"]; ok {
		v := cfg.Bool("backupOnRetentionTrim")
		if ui.BackupOnRetentionTrim != v {
			ui.BackupOnRetentionTrim = v
			changed = true
		}
	}
	if changed {
		_ = a.repo.SaveUISettings(context.Background(), ui)
	}
}

func (a *app) routes() map[string]sdk.HandlerFunc {
	return map[string]sdk.HandlerFunc{
		// 插件 Web 页面与管理 API
		"GET /playback-reporting":                                  a.handlePage,
		"GET /playback-reporting/assets/*":                         a.handleAsset,
		"GET /playback-reporting/api/settings":                     a.handleGetSettings,
		"PUT /playback-reporting/api/settings":                     a.handleUpdateSettings,
		"DELETE /playback-reporting/api/activity/{rowid}":          a.handleDeleteActivity,
		"POST /playback-reporting/api/queries":                     a.handleSaveQuery,
		"DELETE /playback-reporting/api/queries/{id}":              a.handleDeleteQuery,
		"GET /playback-reporting/api/backups":                      a.handleListBackups,
		"GET /playback-reporting/api/backups/{filename}":           a.handleDownloadBackup,
		"DELETE /playback-reporting/api/backups/{filename}":        a.handleDeleteBackup,
		"POST /playback-reporting/api/import/jsonl":                a.handleImportLegacyJSONL,
		"POST /playback-reporting/api/dynamic-libs/sync":           a.handleSyncDynamicLibs,
		"DELETE /playback-reporting/api/dynamic-libs/{externalId}": a.handleDeleteDynamicLib,
		"POST /playback-reporting/api/notify/test":                 a.handleNotifyTest,
		"POST /playback-reporting/api/rank-notify/preview":         a.handleRankNotifyPreview,
		"POST /playback-reporting/api/rank-notify/test":            a.handleRankNotifyTest,
		"GET /playback-reporting/api/played/stats":                 a.handlePlayedStats,

		// 19 个 Emby Playback Reporting（2.1.0.7）完全兼容路由
		"GET /user_usage_stats/session_list":                    a.handleEmbySessionList,
		"GET /user_usage_stats/PlayActivity":                    a.handleEmbyPlayActivity,
		"GET /user_usage_stats/{UserID}/{Date}/GetItems":        a.handleEmbyUserDateItems,
		"GET /user_usage_stats/user_activity":                   a.handleEmbyUserActivity,
		"GET /user_usage_stats/UserPlaylist":                    a.handleEmbyUserPlaylist,
		"GET /user_usage_stats/HourlyReport":                    a.handleEmbyHourlyReport,
		"GET /user_usage_stats/{BreakdownType}/BreakdownReport": a.handleEmbyBreakdownReport,
		"GET /user_usage_stats/TvShowsReport":                   a.handleEmbyTvShowsReport,
		"GET /user_usage_stats/MoviesReport":                    a.handleEmbyMoviesReport,
		"GET /user_usage_stats/type_filter_list":                a.handleEmbyTypeFilterList,
		"GET /user_usage_stats/user_list":                       a.handleEmbyUserList,
		"GET /user_usage_stats/user_manage/{Action}/{Id}":       a.handleEmbyUserManage,
		"POST /user_usage_stats/submit_custom_query":            a.handleEmbyCustomQuery,
		"GET /user_usage_stats/save_backup":                     a.handleEmbySaveBackup,
		"GET /user_usage_stats/load_backup":                     a.handleEmbyLoadBackup,
		"POST /user_usage_stats/import_backup":                  a.handleEmbyImportBackup,
		"GET /user_usage_stats/get_items":                       a.handleEmbyGetItems,
		"GET /user_usage_stats/get_item_stats":                  a.handleEmbyGetItemStats,
		"GET /user_usage_stats/get_item_path":                   a.handleEmbyGetItemPath,
	}
}

func main() {
	a := &app{}
	sdk.Run(&sdk.Plugin{
		OnInit: func(h *sdk.Host) error {
			a.zone = resolveZone(h.TimeZone())
			a.dataDir = h.DataDir()
			a.serverName = h.Server().Name
			a.version = h.Version()

			repo, err := OpenRepo(filepath.Join(h.DataDir(), "playback_reporting.db"), a.zone)
			if err != nil {
				return err
			}
			a.repo = repo
			a.users = newUserCache()
			a.tracker = newPlaybackTracker(repo, a.users)
			// 首次启动时仅在尚未保存过 UI 设置时同步一次宿主 config 默认值
			if _, ok, _ := repo.GetKV(context.Background(), "ui_settings"); !ok {
				a.syncHostConfigToUI(h.Config())
			}
			h.Info("播放历史统计插件已启动", "version", a.version, "timeZone", a.zone.String())
			return nil
		},
		OnConfigure: func(_ *sdk.Host, cfg sdk.Config) error {
			a.syncHostConfigToUI(cfg)
			return nil
		},
		OnEvent: func(h *sdk.Host, ev sdk.Event) {
			if a.tracker != nil {
				a.tracker.handleEvent(h, ev)
			}
		},
		Routes: a.routes(),
		Tasks: map[string]sdk.TaskFunc{
			"TrimDb":          a.taskTrimDb,
			"RunBackup":       a.taskRunBackup,
			"SyncDynamicLibs": a.taskSyncDynamicLibs,
			"ActivityNotify":  a.taskActivityNotify,
			"NewMediaNotify":  a.taskNewMediaNotify,
			"RankNotify":      a.taskRankNotify,
		},
		OnShutdown: func(h *sdk.Host) {
			if a.tracker != nil {
				a.tracker.flushAll()
			}
			if a.repo != nil {
				_ = a.repo.Close()
			}
			h.Info("播放历史统计插件已安全关闭")
		},
	})
}
