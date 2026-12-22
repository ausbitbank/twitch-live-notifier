package main

import (
	"hash/fnv"
	"time"
)

const (
	pollingLiveInterval   = 30 * time.Second
	pollingRecentInterval = 45 * time.Second
	pollingRecentWindow   = 5 * time.Minute
)

// choosePollInterval returns the base interval for monitor checks. Live
// channels use the fast lane, recently live channels use the recent lane, and
// everything else uses the configured poll interval.
func choosePollInterval(settings Settings, channels []Channel, statuses map[string]ChannelStatus, recentlyLive map[string]time.Time, now time.Time) time.Duration {
	normal := time.Duration(normalizePollSeconds(settings.PollSeconds)) * time.Second
	live := false
	recent := false
	for _, channel := range channels {
		if !channel.Enabled {
			continue
		}
		status := statuses[channel.ID]
		if status.Live {
			live = true
			break
		}
		if channelRecentlyLive(channel, status, recentlyLive, now) {
			recent = true
		}
	}
	if live {
		return minPollDuration(normal, pollingLiveInterval)
	}
	if recent {
		return minPollDuration(normal, pollingRecentInterval)
	}
	return normal
}

func (a *App) configuredPollInterval() time.Duration {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return time.Duration(normalizePollSeconds(a.cfg.Settings.PollSeconds)) * time.Second
}

func (a *App) activePollInterval(now time.Time) time.Duration {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return choosePollInterval(a.cfg.Settings, a.cfg.Channels, a.statuses, a.recentlyLive, now)
}

func (a *App) dueLogins(now time.Time, interval time.Duration) []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return dueChannelLogins(a.cfg.Channels, a.statuses, a.recentlyLive, now, interval)
}

func (a *App) nextDueDelay(now time.Time, interval time.Duration) (time.Duration, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return nextChannelDueDelay(a.cfg.Channels, a.statuses, a.recentlyLive, now, interval)
}

func minPollDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func channelRecentlyLive(channel Channel, status ChannelStatus, recentlyLive map[string]time.Time, now time.Time) bool {
	if status.Live {
		return true
	}
	if ended, ok := recentlyLive[channel.ID]; ok && !ended.IsZero() {
		if age := now.Sub(ended); age >= 0 && age <= pollingRecentWindow {
			return true
		}
	}
	if started := parseTime(status.LastStartedAt); !started.IsZero() {
		if age := now.Sub(started); age >= 0 && age <= pollingRecentWindow {
			return true
		}
	}
	return false
}

func channelPollInterval(normal time.Duration, live, recent bool) time.Duration {
	if live {
		return minPollDuration(normal, pollingLiveInterval)
	}
	if recent {
		return minPollDuration(normal, pollingRecentInterval)
	}
	return normal
}

func channelPollJitter(channel Channel, interval time.Duration) time.Duration {
	seconds := int64(interval / time.Second)
	if seconds <= 0 {
		return 0
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(channel.ID))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(channel.Login))
	return time.Duration(int64(hash.Sum64()%uint64(seconds))) * time.Second
}

func channelDueAt(channel Channel, status ChannelStatus, recentlyLive map[string]time.Time, normal time.Duration, now time.Time) (time.Time, bool) {
	lastChecked := parseTime(status.LastChecked)
	if lastChecked.IsZero() {
		return now, true
	}
	live := status.Live
	recent := !live && channelRecentlyLive(channel, status, recentlyLive, now)
	interval := channelPollInterval(normal, live, recent)
	jitter := time.Duration(0)
	if !live && !recent {
		jitter = channelPollJitter(channel, normal)
	}
	return lastChecked.Add(interval + jitter), false
}

func dueChannelLogins(channels []Channel, statuses map[string]ChannelStatus, recentlyLive map[string]time.Time, now time.Time, normal time.Duration) []string {
	logins := make([]string, 0, len(channels))
	for _, channel := range channels {
		if !channel.Enabled {
			continue
		}
		dueAt, neverChecked := channelDueAt(channel, statuses[channel.ID], recentlyLive, normal, now)
		if neverChecked || !now.Before(dueAt) {
			logins = append(logins, channel.Login)
		}
	}
	return logins
}

func nextChannelDueDelay(channels []Channel, statuses map[string]ChannelStatus, recentlyLive map[string]time.Time, now time.Time, normal time.Duration) (time.Duration, bool) {
	found := false
	var next time.Duration
	for _, channel := range channels {
		if !channel.Enabled {
			continue
		}
		dueAt, neverChecked := channelDueAt(channel, statuses[channel.ID], recentlyLive, normal, now)
		if neverChecked {
			return 0, true
		}
		delay := dueAt.Sub(now)
		if delay < 0 {
			delay = 0
		}
		if !found || delay < next {
			next = delay
			found = true
		}
	}
	return next, found
}

// wakeCatchUpNeeded reports whether a timer took far longer than expected,
// which usually means the machine was suspended or asleep.
func wakeCatchUpNeeded(elapsed, expected time.Duration) bool {
	if expected <= 0 || elapsed <= 0 {
		return false
	}
	return elapsed > 2*expected
}

// wallElapsed measures elapsed wall-clock time without the monotonic reading,
// so suspend/resume gaps are visible across ticks.
func wallElapsed(from, to time.Time) time.Duration {
	return to.Round(0).Sub(from.Round(0))
}
