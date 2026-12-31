package services

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/storage"
)

type StatusState string

const (
	StatusOperational StatusState = "operational"
	StatusDegraded    StatusState = "degraded"
	StatusOutage      StatusState = "outage"
)

type StatusRange string

const (
	StatusRange1H  StatusRange = "1h"
	StatusRange24H StatusRange = "24h"
	StatusRange7D  StatusRange = "7d"
	StatusRange30D StatusRange = "30d"
)

const (
	statusRetentionDays    = 30
	statusProbeTimeout     = 2 * time.Second
	statusQueueLagLimit    = 15 * time.Minute
	statusFallbackCacheKey = "status:history:v3"
	statusFallbackCacheTTL = 7 * 24 * time.Hour
)

type StatusComponent struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Status      StatusState `json:"status"`
	Label       string      `json:"label"`
	Detail      string      `json:"detail,omitempty"`
}

type StatusSample struct {
	At     string
	Status StatusState
	Label  string
	Empty  bool
}

type StatusHistory struct {
	Range         StatusRange
	RangeLabel    string
	Title         string
	RecordedLabel string
	Bars          []StatusSample
	RecordedSlots int
	TotalSlots    int
	SampleCount   int
	UptimePercent string
}

type StatusSnapshot struct {
	Status           StatusState
	OperationalCount int
	TotalCount       int
	CheckedAt        time.Time
	Components       []StatusComponent
	History          StatusHistory
}

type statusTimeBucket struct {
	BucketAt       time.Time `db:"bucket_at" json:"bucket_at"`
	TotalChecks    int       `db:"total_checks" json:"total_checks"`
	DegradedChecks int       `db:"degraded_checks" json:"degraded_checks"`
	OutageChecks   int       `db:"outage_checks" json:"outage_checks"`
}

type statusFallbackState struct {
	Minutes []statusTimeBucket `json:"minutes"`
	Hours   []statusTimeBucket `json:"hours"`
}

type statusRangeSpec struct {
	r              StatusRange
	slots          int
	step           time.Duration
	rangeLabel     string
	title          string
	recordedFormat string
	floor          func(time.Time) time.Time
	tooltip        func(time.Time) string
}

var (
	statusFallbackMu sync.Mutex
	statusFallback   statusFallbackState
)

func ParseStatusRange(raw string) StatusRange {
	switch StatusRange(strings.ToLower(strings.TrimSpace(raw))) {
	case StatusRange24H:
		return StatusRange24H
	case StatusRange7D:
		return StatusRange7D
	case StatusRange30D:
		return StatusRange30D
	default:
		return StatusRange1H
	}
}

func utcMinuteFloor(t time.Time) time.Time {
	return t.UTC().Truncate(time.Minute)
}

func utcHourFloor(t time.Time) time.Time {
	return t.UTC().Truncate(time.Hour)
}

func utcSixHourFloor(t time.Time) time.Time {
	return t.UTC().Truncate(6 * time.Hour)
}

func utcDayFloor(t time.Time) time.Time {
	return t.UTC().Truncate(24 * time.Hour)
}

func rangeSpecFor(r StatusRange) statusRangeSpec {
	switch r {
	case StatusRange24H:
		return statusRangeSpec{
			r:              StatusRange24H,
			slots:          24,
			step:           time.Hour,
			rangeLabel:     "Last 24h",
			title:          "Last 24 hours (1 bar per hour, UTC)",
			recordedFormat: "%d / 24 hours recorded",
			floor:          utcHourFloor,
			tooltip: func(slot time.Time) string {
				return slot.UTC().Format("2 Jan, 15:00 UTC")
			},
		}
	case StatusRange7D:
		return statusRangeSpec{
			r:              StatusRange7D,
			slots:          28,
			step:           6 * time.Hour,
			rangeLabel:     "Last 7d",
			title:          "Last 7 days (1 bar per 6 hours, UTC)",
			recordedFormat: "%d / 28 periods recorded",
			floor:          utcSixHourFloor,
			tooltip: func(slot time.Time) string {
				start := slot.UTC()
				return fmt.Sprintf("%s-%s UTC", start.Format("2 Jan, 15:04"), start.Add(6*time.Hour).Format("15:04"))
			},
		}
	case StatusRange30D:
		return statusRangeSpec{
			r:              StatusRange30D,
			slots:          30,
			step:           24 * time.Hour,
			rangeLabel:     "Last 30d",
			title:          "Last 30 days (1 bar per day, UTC)",
			recordedFormat: "%d / 30 days recorded",
			floor:          utcDayFloor,
			tooltip: func(slot time.Time) string {
				return slot.UTC().Format("2 Jan 2006")
			},
		}
	default:
		return statusRangeSpec{
			r:              StatusRange1H,
			slots:          60,
			step:           time.Minute,
			rangeLabel:     "Last 60m",
			title:          "Last 60 minutes (1 bar per minute, UTC)",
			recordedFormat: "%d / 60 minutes recorded",
			floor:          utcMinuteFloor,
			tooltip: func(slot time.Time) string {
				return slot.UTC().Format("2 Jan, 15:04 UTC")
			},
		}
	}
}

func statusWindowStart(now time.Time, r StatusRange) time.Time {
	spec := rangeSpecFor(r)
	end := spec.floor(now)
	return end.Add(-time.Duration(spec.slots-1) * spec.step)
}

func ProbeStatus(ctx context.Context) (overall StatusState, operationalCount int, components []StatusComponent, checkedAt time.Time) {
	checkedAt = date.Now(ctx).UTC()

	components = make([]StatusComponent, 5)
	components[0] = StatusComponent{
		ID:          "web",
		Name:        "Web application & API",
		Description: "App interface, API, and integrations",
		Status:      StatusOperational,
		Label:       statusLabelFor(StatusOperational),
	}

	var wg sync.WaitGroup
	wg.Add(3)

	go func() {
		defer wg.Done()
		dbCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
		defer cancel()

		_, err := db.SelectOne[int](dbCtx, "SELECT 1")
		if err != nil {
			components[1] = StatusComponent{
				ID:          "data",
				Name:        "Core data",
				Description: "Workspaces, records, and accounts",
				Status:      StatusOutage,
				Label:       statusLabelFor(StatusOutage),
				Detail:      "Core data services are temporarily unavailable",
			}
			components[3] = StatusComponent{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      StatusOutage,
				Label:       statusLabelFor(StatusOutage),
				Detail:      "Temporarily unavailable",
			}
			return
		}

		components[1] = StatusComponent{
			ID:          "data",
			Name:        "Core data",
			Description: "Workspaces, records, and accounts",
			Status:      StatusOperational,
			Label:       statusLabelFor(StatusOperational),
		}

		qCtx, qCancel := context.WithTimeout(ctx, statusProbeTimeout)
		defer qCancel()

		delayed, qErr := db.SelectOne[int64](qCtx,
			"SELECT count(*)::bigint FROM jobs WHERE reserved_at IS NULL AND available_at < ?",
			checkedAt.Add(-statusQueueLagLimit),
		)
		switch {
		case qErr != nil:
			components[3] = StatusComponent{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      StatusDegraded,
				Label:       statusLabelFor(StatusDegraded),
				Detail:      "Unable to verify background task status",
			}
		case delayed > 0:
			components[3] = StatusComponent{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      StatusDegraded,
				Label:       statusLabelFor(StatusDegraded),
				Detail:      "Background tasks are experiencing delays",
			}
		default:
			components[3] = StatusComponent{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      StatusOperational,
				Label:       statusLabelFor(StatusOperational),
			}
		}
	}()

	go func() {
		defer wg.Done()
		cacheCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
		defer cancel()

		_, err := cache.Has(cacheCtx, "status:probe")
		if err != nil {
			components[2] = StatusComponent{
				ID:          "cache",
				Name:        "Platform performance",
				Description: "Caching and fast lookups",
				Status:      StatusDegraded,
				Label:       statusLabelFor(StatusDegraded),
				Detail:      "Some requests may be slower than usual",
			}
			return
		}
		components[2] = StatusComponent{
			ID:          "cache",
			Name:        "Platform performance",
			Description: "Caching and fast lookups",
			Status:      StatusOperational,
			Label:       statusLabelFor(StatusOperational),
		}
	}()

	go func() {
		defer wg.Done()
		fileCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
		defer cancel()

		_, err := storage.Exists(fileCtx, ".status-probe")
		if err != nil {
			components[4] = StatusComponent{
				ID:          "files",
				Name:        "Files & documents",
				Description: "Attachments, quotes, and logos",
				Status:      StatusDegraded,
				Label:       statusLabelFor(StatusDegraded),
				Detail:      "File access is temporarily degraded",
			}
			return
		}
		components[4] = StatusComponent{
			ID:          "files",
			Name:        "Files & documents",
			Description: "Attachments, quotes, and logos",
			Status:      StatusOperational,
			Label:       statusLabelFor(StatusOperational),
		}
	}()

	wg.Wait()

	overall = StatusOperational
	for _, component := range components {
		if component.Status == StatusOperational {
			operationalCount++
		}
		if component.Status == StatusOutage {
			overall = StatusOutage
			continue
		}
		if component.Status == StatusDegraded && overall != StatusOutage {
			overall = StatusDegraded
		}
	}

	return overall, operationalCount, components, checkedAt
}

func UpsertStatusSample(ctx context.Context, now time.Time, status StatusState, components []StatusComponent) error {
	bucket := now.UTC().Truncate(time.Minute)
	payload, err := json.Marshal(components)
	if err != nil {
		return fmt.Errorf("marshal status components: %w", err)
	}

	dbCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()

	_, err = db.Exec(dbCtx, `
		INSERT INTO status_samples (bucket_at, status, components, checked_at)
		VALUES (?, ?, ?::jsonb, ?)
		ON CONFLICT (bucket_at) DO UPDATE SET
			status = CASE
				WHEN status_samples.status = 'outage' OR EXCLUDED.status = 'outage' THEN 'outage'
				WHEN status_samples.status = 'degraded' OR EXCLUDED.status = 'degraded' THEN 'degraded'
				ELSE 'operational'
			END,
			components = CASE
				WHEN (CASE EXCLUDED.status WHEN 'outage' THEN 2 WHEN 'degraded' THEN 1 ELSE 0 END)
				     >= (CASE status_samples.status WHEN 'outage' THEN 2 WHEN 'degraded' THEN 1 ELSE 0 END)
				THEN EXCLUDED.components
				ELSE status_samples.components
			END,
			checked_at = EXCLUDED.checked_at`,
		bucket, string(status), string(payload), now.UTC(),
	)
	return err
}

func RecordStatusSample(ctx context.Context) error {
	overall, _, components, checkedAt := ProbeStatus(ctx)
	if components[1].Status != StatusOutage {
		if err := UpsertStatusSample(ctx, checkedAt, overall, components); err != nil {
			slog.WarnContext(ctx, "status probe failed to persist sample", "error", err)
			mergeAndStoreFallback(ctx, checkedAt, overall)
			return nil
		}
		minutes, mErr := queryStatusMinuteBuckets(ctx, statusWindowStart(checkedAt, StatusRange1H))
		hours, hErr := queryStatusHourlyBuckets(ctx, statusWindowStart(checkedAt, StatusRange30D))
		if mErr != nil || hErr != nil {
			if mErr != nil {
				slog.WarnContext(ctx, "status probe failed to refresh minute history cache", "error", mErr)
			}
			if hErr != nil {
				slog.WarnContext(ctx, "status probe failed to refresh hourly history cache", "error", hErr)
			}
			mergeAndStoreFallback(ctx, checkedAt, overall)
			return nil
		}
		storeFallbackBoth(ctx, minutes, hours)
		return nil
	}

	mergeAndStoreFallback(ctx, checkedAt, overall)
	return nil
}

func PruneStatusSamples(ctx context.Context) error {
	cutoff := date.Now(ctx).AddDate(0, 0, -statusRetentionDays)
	_, err := db.Exec(ctx, `DELETE FROM status_samples WHERE bucket_at < ?`, cutoff)
	return err
}

func CollectStatus(ctx context.Context) StatusSnapshot {
	return CollectStatusForRange(ctx, StatusRange1H)
}

func CollectStatusForRange(ctx context.Context, requested StatusRange) StatusSnapshot {
	resolvedRange := ParseStatusRange(string(requested))
	overall, operationalCount, components, checkedAt := ProbeStatus(ctx)

	var (
		rawBuckets   []statusTimeBucket
		loadedFromDB = false
	)

	if components[1].Status != StatusOutage {
		if err := UpsertStatusSample(ctx, checkedAt, overall, components); err != nil {
			slog.WarnContext(ctx, "status page failed to persist sample", "error", err)
		}

		if resolvedRange == StatusRange1H {
			minutes, err := queryStatusMinuteBuckets(ctx, statusWindowStart(checkedAt, StatusRange1H))
			if err != nil {
				slog.WarnContext(ctx, "status page failed to read minute history", "error", err)
			} else {
				storeFallbackMinutes(ctx, minutes)
				rawBuckets = minutes
				loadedFromDB = true
			}
		} else {
			hours, err := queryStatusHourlyBuckets(ctx, statusWindowStart(checkedAt, resolvedRange))
			if err != nil {
				slog.WarnContext(ctx, "status page failed to read hourly history", "error", err)
			} else {
				if resolvedRange == StatusRange30D {
					storeFallbackHours(ctx, hours)
				}
				rawBuckets = hours
				loadedFromDB = true
			}
		}
	}

	if !loadedFromDB {
		fb := mergeAndStoreFallback(ctx, checkedAt, overall)
		if resolvedRange == StatusRange1H {
			rawBuckets = fb.Minutes
		} else {
			rawBuckets = fb.Hours
		}
	}

	return StatusSnapshot{
		Status:           overall,
		OperationalCount: operationalCount,
		TotalCount:       len(components),
		CheckedAt:        checkedAt,
		Components:       components,
		History:          buildStatusHistory(checkedAt, resolvedRange, rawBuckets),
	}
}

func queryStatusMinuteBuckets(ctx context.Context, startAt time.Time) ([]statusTimeBucket, error) {
	dbCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()

	return db.Select[statusTimeBucket](dbCtx, `
		SELECT
			bucket_at,
			1::int AS total_checks,
			CASE WHEN status = 'degraded' THEN 1 ELSE 0 END::int AS degraded_checks,
			CASE WHEN status = 'outage' THEN 1 ELSE 0 END::int AS outage_checks
		FROM status_samples
		WHERE bucket_at >= ?
		ORDER BY bucket_at ASC`,
		startAt.UTC(),
	)
}

func queryStatusHourlyBuckets(ctx context.Context, startAt time.Time) ([]statusTimeBucket, error) {
	dbCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()

	return db.Select[statusTimeBucket](dbCtx, `
		SELECT
			date_trunc('hour', bucket_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket_at,
			count(*)::int AS total_checks,
			count(*) FILTER (WHERE status = 'degraded')::int AS degraded_checks,
			count(*) FILTER (WHERE status = 'outage')::int AS outage_checks
		FROM status_samples
		WHERE bucket_at >= ?
		GROUP BY 1
		ORDER BY 1 ASC`,
		startAt.UTC(),
	)
}

func copyBuckets(src []statusTimeBucket) []statusTimeBucket {
	dst := make([]statusTimeBucket, len(src))
	copy(dst, src)
	return dst
}

func writeFallbackCache(ctx context.Context, state statusFallbackState) {
	cacheCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()
	if err := cache.Put(cacheCtx, statusFallbackCacheKey, state, statusFallbackCacheTTL); err != nil {
		slog.WarnContext(ctx, "status fallback cache write failed", "error", err)
	}
}

func storeFallbackMinutes(ctx context.Context, minutes []statusTimeBucket) {
	copied := copyBuckets(minutes)

	statusFallbackMu.Lock()
	statusFallback.Minutes = copied
	snapshot := statusFallbackState{
		Minutes: copyBuckets(statusFallback.Minutes),
		Hours:   copyBuckets(statusFallback.Hours),
	}
	statusFallbackMu.Unlock()

	writeFallbackCache(ctx, snapshot)
}

func storeFallbackHours(ctx context.Context, hours []statusTimeBucket) {
	copied := copyBuckets(hours)

	statusFallbackMu.Lock()
	statusFallback.Hours = copied
	snapshot := statusFallbackState{
		Minutes: copyBuckets(statusFallback.Minutes),
		Hours:   copyBuckets(statusFallback.Hours),
	}
	statusFallbackMu.Unlock()

	writeFallbackCache(ctx, snapshot)
}

func storeFallbackBoth(ctx context.Context, minutes, hours []statusTimeBucket) {
	mCopy := copyBuckets(minutes)
	hCopy := copyBuckets(hours)

	statusFallbackMu.Lock()
	statusFallback = statusFallbackState{
		Minutes: mCopy,
		Hours:   hCopy,
	}
	snapshot := statusFallbackState{
		Minutes: copyBuckets(mCopy),
		Hours:   copyBuckets(hCopy),
	}
	statusFallbackMu.Unlock()

	writeFallbackCache(ctx, snapshot)
}

func mergeBucketSample(current []statusTimeBucket, status StatusState, start, end time.Time, floor func(time.Time) time.Time) []statusTimeBucket {
	filtered := make([]statusTimeBucket, 0, len(current)+1)
	foundEnd := false
	for _, b := range current {
		slot := floor(b.BucketAt)
		if slot.Before(start) || slot.After(end) {
			continue
		}
		b.BucketAt = slot
		if slot.Equal(end) {
			foundEnd = true
			b.TotalChecks++
			switch status {
			case StatusOutage:
				b.OutageChecks++
			case StatusDegraded:
				b.DegradedChecks++
			}
		}
		filtered = append(filtered, b)
	}
	if !foundEnd {
		entry := statusTimeBucket{
			BucketAt:    end,
			TotalChecks: 1,
		}
		switch status {
		case StatusOutage:
			entry.OutageChecks = 1
		case StatusDegraded:
			entry.DegradedChecks = 1
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func mergeAndStoreFallback(ctx context.Context, now time.Time, status StatusState) statusFallbackState {
	statusFallbackMu.Lock()
	defer statusFallbackMu.Unlock()

	current := statusFallbackState{
		Minutes: copyBuckets(statusFallback.Minutes),
		Hours:   copyBuckets(statusFallback.Hours),
	}

	cacheCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()
	if cached, found, err := cache.Get[statusFallbackState](cacheCtx, statusFallbackCacheKey); err == nil && found && (len(cached.Minutes) > 0 || len(cached.Hours) > 0) {
		current = cached
	}

	minuteEnd := utcMinuteFloor(now)
	minuteStart := statusWindowStart(now, StatusRange1H)
	hourEnd := utcHourFloor(now)
	hourStart := statusWindowStart(now, StatusRange30D)

	next := statusFallbackState{
		Minutes: mergeBucketSample(current.Minutes, status, minuteStart, minuteEnd, utcMinuteFloor),
		Hours:   mergeBucketSample(current.Hours, status, hourStart, hourEnd, utcHourFloor),
	}

	statusFallback = next
	if err := cache.Put(cacheCtx, statusFallbackCacheKey, next, statusFallbackCacheTTL); err != nil {
		slog.WarnContext(ctx, "status fallback cache write failed", "error", err)
	}

	return statusFallbackState{
		Minutes: copyBuckets(next.Minutes),
		Hours:   copyBuckets(next.Hours),
	}
}

func buildStatusHistory(now time.Time, r StatusRange, rawBuckets []statusTimeBucket) StatusHistory {
	spec := rangeSpecFor(r)
	end := spec.floor(now)
	start := end.Add(-time.Duration(spec.slots-1) * spec.step)

	bySlot := make(map[time.Time]statusTimeBucket, len(rawBuckets))
	for _, b := range rawBuckets {
		if b.TotalChecks <= 0 {
			continue
		}
		slot := spec.floor(b.BucketAt)
		if slot.Before(start) || slot.After(end) {
			continue
		}
		agg := bySlot[slot]
		agg.BucketAt = slot
		agg.TotalChecks += b.TotalChecks
		agg.DegradedChecks += b.DegradedChecks
		agg.OutageChecks += b.OutageChecks
		bySlot[slot] = agg
	}

	bars := make([]StatusSample, spec.slots)
	recordedSlots := 0
	totalChecks := 0
	totalOutages := 0

	for i := range spec.slots {
		slot := start.Add(time.Duration(i) * spec.step)
		at := spec.tooltip(slot)

		b, ok := bySlot[slot]
		if !ok || b.TotalChecks == 0 {
			bars[i] = StatusSample{
				At:    at,
				Label: "No data",
				Empty: true,
			}
			continue
		}

		recordedSlots++
		totalChecks += b.TotalChecks
		totalOutages += b.OutageChecks

		switch {
		case b.OutageChecks > 0:
			bars[i] = StatusSample{
				At:     at,
				Status: StatusOutage,
				Label:  fmt.Sprintf("Service disruption (%d/%d %s disrupted)", b.OutageChecks, b.TotalChecks, pluralCheck(b.TotalChecks)),
			}
		case b.DegradedChecks > 0:
			bars[i] = StatusSample{
				At:     at,
				Status: StatusDegraded,
				Label:  fmt.Sprintf("Degraded performance (%d/%d %s degraded)", b.DegradedChecks, b.TotalChecks, pluralCheck(b.TotalChecks)),
			}
		default:
			bars[i] = StatusSample{
				At:     at,
				Status: StatusOperational,
				Label:  fmt.Sprintf("Operational (%d %s)", b.TotalChecks, pluralCheck(b.TotalChecks)),
			}
		}
	}

	uptimePct := "100.0%"
	if totalChecks > 0 {
		uptimePct = fmt.Sprintf("%.1f%%", float64(totalChecks-totalOutages)*100/float64(totalChecks))
	}

	return StatusHistory{
		Range:         spec.r,
		RangeLabel:    spec.rangeLabel,
		Title:         spec.title,
		RecordedLabel: fmt.Sprintf(spec.recordedFormat, recordedSlots),
		Bars:          bars,
		RecordedSlots: recordedSlots,
		TotalSlots:    spec.slots,
		SampleCount:   totalChecks,
		UptimePercent: uptimePct,
	}
}

func pluralCheck(n int) string {
	if n == 1 {
		return "check"
	}
	return "checks"
}

func statusLabelFor(s StatusState) string {
	switch s {
	case StatusOutage:
		return "Service disruption"
	case StatusDegraded:
		return "Degraded performance"
	default:
		return "Operational"
	}
}
