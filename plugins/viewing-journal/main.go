package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

type application struct {
	state   atomic.Pointer[journalRuntime]
	release pluginReleaseChecker
}

type journalRuntime struct {
	history        *journal
	version        string
	zone           *time.Location
	lookup         chan string
	pending        sync.Map
	nextEmbyUpdate chan struct{}
	context        context.Context
	agentClient    *http.Client
	adminSession   *adminSession
	traffic        playbackTraffic
	cancel         context.CancelFunc
	workers        sync.WaitGroup
	badEvents      atomic.Uint64
}

func main() {
	app := &application{}
	sdk.Run(&sdk.Plugin{
		OnInit: app.start,
		OnConfigure: func(_ *sdk.Host, config sdk.Config) error {
			_, err := readNextEmbyConfig(config)
			return err
		},
		OnEvent: app.receive, OnShutdown: app.stop, Routes: app.routes(),
	})
}

func (app *application) start(host *sdk.Host) error {
	if app.state.Load() != nil {
		return fmt.Errorf("观影簿已经启动")
	}
	store, err := openJournal(host.DataDir())
	if err != nil {
		return err
	}
	zone, err := time.LoadLocation(host.TimeZone())
	if err != nil || host.TimeZone() == "" {
		zone = time.UTC
	}
	ctx, cancel := context.WithCancel(context.Background())
	agentClient := newNextEmbyClient()
	agentClient.Timeout = 20 * time.Second
	run := &journalRuntime{
		history:        store,
		version:        host.Version(),
		zone:           zone,
		lookup:         make(chan string, 128),
		nextEmbyUpdate: make(chan struct{}, 1),
		context:        ctx,
		agentClient:    agentClient,
		adminSession:   newAdminSession(agentClient),
		traffic: playbackTraffic{
			wake:   make(chan struct{}, 1),
			report: store.setTrafficStatus,
			save:   store.saveTrafficEstimates,
		},
		cancel: cancel,
	}
	run.workers.Add(4)
	go run.resolveTitles(ctx, host)
	go run.savePeriodically(ctx, host)
	go run.pollNextEmby(ctx, host)
	go run.measurePlaybackTraffic(ctx, host)
	app.state.Store(run)
	host.Info("观影簿已启动", "version", run.version, "timeZone", zone.String())
	return nil
}

func (app *application) receive(host *sdk.Host, event sdk.Event) {
	run := app.state.Load()
	if run == nil {
		return
	}
	switch event.Name {
	case "playback.started", "playback.paused", "playback.progress", "playback.stopped":
	default:
		return
	}
	playback, err := readPlayback(event)
	if err != nil {
		count := run.badEvents.Add(1)
		if count == 1 || count%100 == 0 {
			host.Warn("无法匹配播放事件身份", "event", event.Name, "count", count, "reason", err.Error())
		}
		return
	}
	row := run.history.apply(event.Name, playback)
	if row.ID == "" {
		return
	}
	config, _ := readNextEmbyConfig(host.Config())
	run.traffic.record(config, event.Name, row, playback.TimedOut, time.Now())
	if event.Name == "playback.started" || event.Name == "playback.stopped" {
		run.schedule(row.ItemID)
	}
	if event.Name == "playback.started" {
		select {
		case run.nextEmbyUpdate <- struct{}{}:
		default:
		}
	}
}

func (run *journalRuntime) schedule(id string) {
	if id == "" || run.history.hasTitle(id) {
		return
	}
	if _, queued := run.pending.LoadOrStore(id, struct{}{}); queued {
		return
	}
	select {
	case run.lookup <- id:
	default:
		run.pending.Delete(id)
	}
}

func (run *journalRuntime) resolveTitles(ctx context.Context, host *sdk.Host) {
	defer run.workers.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-run.lookup:
			if ctx.Err() != nil {
				return
			}
			if !run.history.hasTitle(id) {
				request, cancel := context.WithTimeout(ctx, 3*time.Second)
				item, err := host.Item(request, id)
				cancel()
				if err == nil && usableItem(item) {
					run.history.addTitle(id, item)
				}
			}
			run.pending.Delete(id)
		}
	}
}

func (run *journalRuntime) savePeriodically(ctx context.Context, host *sdk.Host) {
	defer run.workers.Done()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := run.history.save(); err != nil {
				host.Warn("观影记录保存失败，将重试", "error", err.Error())
			}
		}
	}
}

func (app *application) stop(host *sdk.Host) {
	run := app.state.Swap(nil)
	if run == nil {
		return
	}
	run.history.seal()
	run.cancel()
	run.agentClient.CloseIdleConnections()
	run.workers.Wait()
	if err := run.history.save(); err != nil {
		host.Error("观影记录停止时保存失败", "error", err.Error())
	}
}
