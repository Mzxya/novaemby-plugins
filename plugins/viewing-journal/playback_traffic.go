package main

import (
	"context"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const (
	trafficStartWindow = 12 * time.Second
	trafficSettleDelay = 5 * time.Second
	trafficEndWindow   = 90 * time.Second
	trafficPoll        = 3 * time.Second
	trafficMaxAge      = 24 * time.Hour
)

type accountTraffic struct {
	day, week float64
	hasWeek   bool
}

type trafficGroup struct {
	name                      string
	active                    map[string]time.Time
	ended                     map[string]viewingRow
	startDue, endDue, expires time.Time
	baseline                  *accountTraffic
	revision                  uint64
	pendingChange             float64
	blockedBy, lastOutcome    string
}

type playbackTraffic struct {
	mu     sync.Mutex
	config nextEmbyConfig
	groups map[string]*trafficGroup
	wake   chan struct{}
	report func(id, status string)
	save   func(map[string]float64, string)
}

type trafficSample struct {
	user     string
	group    *trafficGroup
	revision uint64
	end      bool
}

func (traffic *playbackTraffic) reportStatus(id, status string) {
	if traffic.report != nil {
		traffic.report(id, status)
	}
}

// A group uses one baseline for this account, including episodes that start
// while the previous one is settling. Invalidate the whole baseline if any
// part of the account increment cannot safely be shared.
func (traffic *playbackTraffic) block(group *trafficGroup, status string) {
	if group.blockedBy == "" {
		group.blockedBy = status
		group.baseline = nil
	}
	for id := range group.ended {
		traffic.reportStatus(id, group.blockedBy)
	}
	clear(group.ended)
}

func (traffic *playbackTraffic) setConfig(config nextEmbyConfig) {
	if traffic.config == config {
		return
	}
	for _, group := range traffic.groups {
		traffic.block(group, "interrupted")
	}
	traffic.config = config
}

func (traffic *playbackTraffic) prune(now time.Time, arrivingID string) {
	for user, group := range traffic.groups {
		for id, updated := range group.active {
			if id != arrivingID && now.Sub(updated) > staleAfter {
				delete(group.active, id)
				traffic.block(group, "stop_timeout")
				if len(group.active) == 0 {
					group.expires = updated.Add(staleAfter + trafficEndWindow)
				}
			}
		}
		if !now.Before(group.expires) {
			status := group.lastOutcome
			if status == "" {
				status = "stats_unavailable"
			}
			traffic.block(group, status)
		}
		if len(group.active) == 0 && group.blockedBy != "" && !now.Before(group.expires) {
			delete(traffic.groups, user)
		}
	}
}

func (traffic *playbackTraffic) record(config nextEmbyConfig, event string, row viewingRow, timedOut bool, now time.Time) {
	traffic.mu.Lock()
	defer traffic.mu.Unlock()
	traffic.setConfig(config)
	traffic.prune(now, row.ID)
	if traffic.groups == nil {
		traffic.groups = make(map[string]*trafficGroup)
	}
	group := traffic.groups[row.UserID]
	if group == nil {
		group = &trafficGroup{
			name: row.UserName, startDue: row.StartedAt.Add(trafficStartWindow), expires: now.Add(trafficMaxAge),
			active: make(map[string]time.Time), ended: make(map[string]viewingRow),
		}
		traffic.groups[row.UserID] = group
		if event != "playback.started" {
			group.blockedBy = "no_baseline"
		}
	}
	if !config.hasAdmin() {
		traffic.block(group, "admin_required")
	}
	if row.UserName != "" && row.UserName != group.name {
		if group.name != "" {
			traffic.block(group, "account_changed")
		}
		group.name = row.UserName
	}
	if group.name != "" {
		for user, other := range traffic.groups {
			if user != row.UserID && other.name == group.name {
				traffic.block(other, "overlap")
				traffic.block(group, "overlap")
			}
		}
	}
	switch event {
	case "playback.started":
		group.active[row.ID] = now
		group.endDue = time.Time{}
		group.expires = group.startDue.Add(trafficMaxAge - trafficStartWindow)
		group.revision++
		group.pendingChange = 0
		group.lastOutcome = ""
	case "playback.stopped":
		_, known := group.active[row.ID]
		delete(group.active, row.ID)
		group.ended[row.ID] = row
		switch {
		case timedOut:
			traffic.block(group, "stop_timeout")
		case row.EndedAt != nil && now.Sub(*row.EndedAt) >= trafficEndWindow:
			traffic.block(group, "late_stop")
		case !known || group.baseline == nil:
			traffic.block(group, "no_baseline")
		case group.blockedBy != "":
			traffic.block(group, group.blockedBy)
		default:
			traffic.reportStatus(row.ID, "pending")
		}
		if len(group.active) == 0 {
			// A failed group still owns this settlement window. A quick
			// restart cannot safely sample a clean baseline yet.
			group.expires = now.Add(trafficEndWindow)
			if group.blockedBy == "" {
				group.endDue = now.Add(trafficSettleDelay)
			}
		}
	default:
		if _, known := group.active[row.ID]; !known {
			traffic.block(group, "no_baseline")
		}
		group.active[row.ID] = now
		return
	}
	select {
	case traffic.wake <- struct{}{}:
	default:
	}
}

func (traffic *playbackTraffic) due(config nextEmbyConfig, now time.Time) []trafficSample {
	traffic.mu.Lock()
	defer traffic.mu.Unlock()
	traffic.setConfig(config)
	traffic.prune(now, "")
	var jobs []trafficSample
	for user, group := range traffic.groups {
		if group.blockedBy != "" || group.name == "" {
			continue
		}
		job := trafficSample{user: user, group: group, revision: group.revision}
		if group.baseline == nil && now.Before(group.startDue) {
			jobs = append(jobs, job)
		} else if !group.endDue.IsZero() && !now.Before(group.endDue) {
			job.end = true
			jobs = append(jobs, job)
		}
	}
	return jobs
}

func (traffic *playbackTraffic) apply(config nextEmbyConfig, jobs []trafficSample, accounts map[string]any, now time.Time) {
	traffic.mu.Lock()
	defer traffic.mu.Unlock()
	if config != traffic.config {
		return
	}
	for _, job := range jobs {
		group := traffic.groups[job.user]
		if group == nil || group != job.group || group.blockedBy != "" || !now.Before(group.expires) {
			continue
		}
		if job.end {
			if group.revision != job.revision || group.endDue.IsZero() || now.Before(group.endDue) {
				continue
			}
			delay := trafficPoll
			if group.expires.Sub(now) < trafficEndWindow-15*time.Second {
				delay *= 3
			}
			group.endDue = now.Add(delay)
		}
		fields, _ := accounts[group.name].(map[string]any)
		day, ok := agentSafeNumber(fields["traf_1d"])
		if !ok {
			group.pendingChange = 0
			group.lastOutcome = "account_unavailable"
			if accounts == nil {
				group.lastOutcome = "stats_unavailable"
			}
			continue
		}
		var current accountTraffic
		current.day, _ = day.Float64()
		if week, ok := agentSafeNumber(fields["traf_7d"]); ok {
			current.week, _ = week.Float64()
			current.hasWeek = true
		}
		if !job.end {
			if group.baseline == nil && now.Before(group.startDue) {
				group.baseline = &current
			}
			continue
		}
		change := current.day - group.baseline.day
		if change <= 0 {
			group.pendingChange = 0
			group.lastOutcome = "no_increase"
			continue
		}
		if group.baseline.hasWeek && current.hasWeek && math.Abs(change-(current.week-group.baseline.week)) > 1 {
			group.pendingChange = 0
			group.lastOutcome = "totals_conflict"
			continue
		}
		if change != group.pendingChange {
			group.pendingChange = change
			group.lastOutcome = "unsettled"
			continue
		}
		amounts := divideTraffic(group.ended, change)
		switch {
		case len(amounts) == 0:
			traffic.block(group, "missing_playback_time")
		case traffic.save != nil:
			source := ""
			if len(amounts) > 1 {
				source = "account_split"
			}
			traffic.save(amounts, source)
		}
		delete(traffic.groups, job.user)
	}
}

func divideTraffic(rows map[string]viewingRow, total float64) map[string]float64 {
	if len(rows) == 0 {
		return nil
	}
	useBitrate := true
	ids := make([]string, 0, len(rows))
	for id, row := range rows {
		ids = append(ids, id)
		useBitrate = useBitrate && row.trafficBitrate() > 0
	}
	amounts := make(map[string]float64, len(rows))
	if len(ids) == 1 {
		amounts[ids[0]] = total
		return amounts
	}
	sort.Strings(ids)
	var weightSum float64
	largest := ids[0]
	for _, id := range ids {
		row := rows[id]
		weight := row.trafficPlayedSeconds()
		if weight <= 0 {
			return nil
		}
		if useBitrate {
			weight *= row.trafficBitrate()
		}
		amounts[id] = weight
		weightSum += weight
		if weight > amounts[largest] {
			largest = id
		}
	}
	remaining := total
	for _, id := range ids {
		if id == largest {
			continue
		}
		amounts[id] = total * (amounts[id] / weightSum)
		remaining -= amounts[id]
	}
	amounts[largest] = remaining
	return amounts
}

func (run *journalRuntime) measurePlaybackTraffic(ctx context.Context, host *sdk.Host) {
	defer run.workers.Done()
	ticker := time.NewTicker(trafficPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-run.traffic.wake:
		case <-ticker.C:
		}
		if ctx.Err() != nil {
			return
		}
		config, _ := readNextEmbyConfig(host.Config())
		jobs := run.traffic.due(config, time.Now())
		if len(jobs) == 0 {
			continue
		}
		sampleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		accounts, _ := readAccountActivity(sampleCtx, func(request *http.Request) (*http.Response, error) {
			return run.adminSession.do(request, config)
		}, config, true)
		cancel()
		current, _ := readNextEmbyConfig(host.Config())
		if current == config {
			run.traffic.apply(config, jobs, accounts, time.Now())
		}
	}
}
