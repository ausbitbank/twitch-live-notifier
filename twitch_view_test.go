package main

import (
	"testing"
	"time"
)

func TestStreamInfoFromTwitch(t *testing.T) {
	user := &twitchUser{
		Login:           "alpha",
		DisplayName:     "Alpha",
		ProfileImageURL: "avatar",
		Stream: &twitchStream{
			ID:           "stream1",
			Title:        "Speedrun",
			ViewersCount: 42,
			CreatedAt:    time.Now().UTC().Format(time.RFC3339),
			Game:         twitchGame{Name: "Celeste"},
		},
	}
	info := streamInfoFromTwitch(user, true)
	if info.StreamID != "stream1" || info.Streamer != "Alpha" || info.Game != "Celeste" || info.Viewers != 42 {
		t.Fatalf("streamInfo = %+v", info)
	}
	if displayNameFor(nil, "fallback") != "fallback" {
		t.Fatal("displayNameFor did not use the fallback")
	}
	if channelURLFor(user, "alpha") != "https://www.twitch.tv/alpha" {
		t.Fatalf("channelURL = %q", channelURLFor(user, "alpha"))
	}
	if info := streamInfoFromTwitch(nil, true); info.Live || info.Title != "" {
		t.Fatalf("nil user produced %+v", info)
	}
}
