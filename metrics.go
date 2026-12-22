package main

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

var metricDeliveryKinds = map[string]bool{
	deliveryKindPosted:    true,
	deliveryKindEdited:    true,
	deliveryKindCleaned:   true,
	deliveryKindSkipped:   true,
	deliveryKindError:     true,
	deliveryKindReminder:  true,
	deliveryKindMilestone: true,
	deliveryKindFiltered:  true,
	deliveryKindOpsAlert:  true,
	deliveryKindCatchUp:   true,
	deliveryKindUndo:      true,
	deliveryKindBackup:    true,
	deliveryKindEdit:      true,
}

func metricLabelValue(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return replacer.Replace(value)
}

// prometheusMetrics renders the bounded Prometheus text exposition for the
// dashboard. It deliberately exposes only counts and timestamps, never URLs,
// titles, streamer logins, or tokens.
func (a *App) prometheusMetrics() string {
	snapshot := a.StateSnapshot()
	var builder strings.Builder

	builder.WriteString("# HELP tld_up Whether the dashboard process is serving.\n")
	builder.WriteString("# TYPE tld_up gauge\n")
	builder.WriteString("tld_up 1\n")

	builder.WriteString("# HELP tld_version_info Build version information.\n")
	builder.WriteString("# TYPE tld_version_info gauge\n")
	fmt.Fprintf(&builder, "tld_version_info{version=\"%s\"} 1\n", metricLabelValue(snapshot.Version))

	var enabledChannels, disabledChannels, destinations, liveStreams int
	for _, channel := range snapshot.Config.Channels {
		if channel.Enabled {
			enabledChannels++
		} else {
			disabledChannels++
		}
		destinations += len(channel.Destinations)
	}
	for _, status := range snapshot.Statuses {
		if status.Live {
			liveStreams++
		}
	}

	builder.WriteString("# HELP tld_channels Configured channels by enabled state.\n")
	builder.WriteString("# TYPE tld_channels gauge\n")
	fmt.Fprintf(&builder, "tld_channels{enabled=\"true\"} %d\n", enabledChannels)
	fmt.Fprintf(&builder, "tld_channels{enabled=\"false\"} %d\n", disabledChannels)

	builder.WriteString("# HELP tld_destinations Configured channel destinations.\n")
	builder.WriteString("# TYPE tld_destinations gauge\n")
	fmt.Fprintf(&builder, "tld_destinations %d\n", destinations)

	builder.WriteString("# HELP tld_live_streams Channels currently reporting live.\n")
	builder.WriteString("# TYPE tld_live_streams gauge\n")
	fmt.Fprintf(&builder, "tld_live_streams %d\n", liveStreams)

	builder.WriteString("# HELP tld_checking Whether a check is running.\n")
	builder.WriteString("# TYPE tld_checking gauge\n")
	checking := 0
	if snapshot.Checking {
		checking = 1
	}
	fmt.Fprintf(&builder, "tld_checking %d\n", checking)

	lastCheck := 0.0
	if parsed, err := time.Parse(time.RFC3339, snapshot.LastCheck); err == nil {
		lastCheck = float64(parsed.Unix())
	}
	builder.WriteString("# HELP tld_last_check_timestamp_seconds Unix time of the last completed check.\n")
	builder.WriteString("# TYPE tld_last_check_timestamp_seconds gauge\n")
	fmt.Fprintf(&builder, "tld_last_check_timestamp_seconds %.0f\n", lastCheck)

	builder.WriteString("# HELP tld_check_summary Results of the last check.\n")
	builder.WriteString("# TYPE tld_check_summary gauge\n")
	fmt.Fprintf(&builder, "tld_check_summary{result=\"channels\"} %d\n", snapshot.LastCheckSummary.Channels)
	fmt.Fprintf(&builder, "tld_check_summary{result=\"live\"} %d\n", snapshot.LastCheckSummary.Live)
	fmt.Fprintf(&builder, "tld_check_summary{result=\"posted\"} %d\n", snapshot.LastCheckSummary.Posted)
	fmt.Fprintf(&builder, "tld_check_summary{result=\"errors\"} %d\n", snapshot.LastCheckSummary.Errors)

	deliveryCounts := make(map[string]int)
	if log := a.deliveryHistoryLog(); log != nil {
		records, _ := log.List(0, DeliveryFilters{})
		for _, record := range records {
			kind := record.Kind
			if !metricDeliveryKinds[kind] {
				kind = "other"
			}
			level := string(record.Level)
			switch level {
			case string(deliveryLevelInfo), string(deliveryLevelSuccess), string(deliveryLevelError):
			default:
				level = "unknown"
			}
			deliveryCounts[kind+"\x00"+level]++
		}
	}
	builder.WriteString("# HELP tld_delivery_total Delivery history entries by kind and level.\n")
	builder.WriteString("# TYPE tld_delivery_total counter\n")
	keys := make([]string, 0, len(deliveryCounts))
	for key := range deliveryCounts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := strings.SplitN(key, "\x00", 2)
		fmt.Fprintf(&builder, "tld_delivery_total{kind=\"%s\",level=\"%s\"} %d\n",
			metricLabelValue(parts[0]), metricLabelValue(parts[1]), deliveryCounts[key])
	}

	backupCount := 0
	if snapshots, err := listBackups(a.backupDir()); err == nil {
		backupCount = len(snapshots)
	}
	builder.WriteString("# HELP tld_backup_snapshots_total Automatic config snapshots on disk.\n")
	builder.WriteString("# TYPE tld_backup_snapshots_total gauge\n")
	fmt.Fprintf(&builder, "tld_backup_snapshots_total %d\n", backupCount)

	builder.WriteString("# HELP tld_undo_available Whether a destructive change can be undone.\n")
	builder.WriteString("# TYPE tld_undo_available gauge\n")
	undoAvailable := 0
	state := a.editState()
	state.mu.Lock()
	if len(state.undo) > 0 {
		undoAvailable = 1
	}
	state.mu.Unlock()
	fmt.Fprintf(&builder, "tld_undo_available %d\n", undoAvailable)

	return builder.String()
}

func registerMetricsRoutes(mux *http.ServeMux, app *App) {
	if mux == nil {
		return
	}
	mux.HandleFunc("GET /api/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, app.prometheusMetrics())
	})
}
