package main

import (
	"net/url"
	"strconv"
	"strings"
	"time"
	"twitch-live-notifier/internal/formatutil"
)

func streamInfoFromTwitch(user *twitchUser, preferLive bool) StreamInfo {
	if user == nil {
		return StreamInfo{}
	}
	login := strings.ToLower(strings.TrimSpace(user.Login))
	if login == "" {
		login = strings.ToLower(strings.TrimSpace(user.DisplayName))
	}
	info := StreamInfo{
		Login:     login,
		Streamer:  displayNameFor(user, ""),
		URL:       channelURLFor(user, ""),
		VODURL:    latestVODURL(user, login),
		AvatarURL: user.ProfileImageURL,
		Live:      preferLive && user.Stream != nil,
	}
	if preferLive && user.Stream != nil {
		stream := user.Stream
		info.StreamID = stream.ID
		info.Title = streamTitle(stream)
		info.Game = strings.TrimSpace(stream.Game.Name)
		info.Thumbnail = formatutil.FirstNonEmpty(stream.PreviewImageURL, user.BannerImageURL, user.ProfileImageURL)
		info.Viewers = stream.ViewersCount
		if started, err := time.Parse(time.RFC3339, stream.CreatedAt); err == nil {
			info.StartedAt = started
		}
		return info
	}
	if user.LastBroadcast != nil {
		broadcast := user.LastBroadcast
		info.Title = strings.TrimSpace(broadcast.Title)
		if info.Title == "" {
			info.Title = "Untitled stream"
		}
		info.Game = strings.TrimSpace(broadcast.Game.Name)
		info.Thumbnail = formatutil.FirstNonEmpty(user.BannerImageURL, broadcast.Game.BoxArtURL, user.ProfileImageURL)
		if started, err := time.Parse(time.RFC3339, broadcast.StartedAt); err == nil {
			info.StartedAt = started
		}
		return info
	}
	info.Title = "No streams yet"
	return info
}

func latestVODURL(user *twitchUser, login string) string {
	if user == nil {
		return ""
	}
	for _, edge := range user.Videos.Edges {
		if id := strings.TrimSpace(edge.Node.ID); id != "" {
			return "https://www.twitch.tv/videos/" + id
		}
	}
	if login != "" && user.LastBroadcast == nil && user.Stream == nil {
		return "https://www.twitch.tv/" + strings.ToLower(login) + "/videos"
	}
	return ""
}

func sampleStreamInfo() StreamInfo {
	now := time.Now().Add(-2*time.Hour - 14*time.Minute)
	return StreamInfo{
		StreamID:  "sample-stream",
		Login:     "your_channel",
		Streamer:  "Your Streamer",
		Title:     "Cozy Saturday hangout — come say hi!",
		Game:      "Just Chatting",
		URL:       "https://www.twitch.tv/",
		Thumbnail: "",
		Viewers:   128,
		StartedAt: now,
		Live:      true,
	}
}

func displayNameFor(user *twitchUser, fallback string) string {
	if user != nil {
		if name := strings.TrimSpace(user.DisplayName); name != "" {
			return name
		}
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return fallback
	}
	return "This channel"
}

func streamTitle(stream *twitchStream) string {
	if stream == nil {
		return "Untitled stream"
	}
	if title := strings.TrimSpace(stream.Title); title != "" {
		return title
	}
	return "Untitled stream"
}

func channelURLFor(user *twitchUser, fallbackLogin string) string {
	login := strings.TrimSpace(fallbackLogin)
	if user != nil {
		login = formatutil.FirstNonEmpty(strings.ToLower(strings.TrimSpace(user.Login)), strings.ToLower(strings.TrimSpace(user.DisplayName)), login)
	}
	if login == "" {
		return "https://www.twitch.tv/"
	}
	return "https://www.twitch.tv/" + strings.ToLower(strings.ReplaceAll(login, " ", ""))
}

func withCacheBuster(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return raw
	}
	query := u.Query()
	query.Set("cb", strconv.FormatInt(time.Now().Unix(), 10))
	u.RawQuery = query.Encode()
	return u.String()
}
