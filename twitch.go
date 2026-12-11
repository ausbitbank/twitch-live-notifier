package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"twitch-live-notifier/internal/retry"
)

const (
	twitchWebClientID = "kimne78kx3ncx6brgo4mv6wki5h1ko"
	userAgent         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

const (
	twitchMaxAttempts = 3
)

// twitchUserFields is shared by the single-channel query and the batched
// alias query so both paths always request the same profile, stream, and
// archive fields.
const twitchUserFields = `    login
    displayName
    profileImageURL(width: 600)
    bannerImageURL
    stream {
      id
      title
      previewImageURL(width: 1280, height: 720)
      viewersCount
      createdAt
      game {
        name
      }
    }
    lastBroadcast {
      id
      title
      startedAt
      game {
        id
        name
        boxArtURL(width: 600, height: 800)
      }
    }
    videos(first: 1, type: ARCHIVE) {
      edges {
        node {
          id
        }
      }
    }`

const twitchGQLQuery = `query ChannelData($login: String!) {
  user(login: $login) {
` + twitchUserFields + `
  }
}`

// errTwitchChannelNotFound is returned by both fetch paths so callers can
// report a consistent "channel missing" reason without leaking the alias index.
var errTwitchChannelNotFound = errors.New("Twitch did not return this channel")

var (
	twitchGQLURL    = "https://gql.twitch.tv/gql"
	httpClient      = &http.Client{Timeout: 15 * time.Second}
	twitchRetryBase = 400 * time.Millisecond
	twitchRetryMax  = 5 * time.Second
)

type twitchGame struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	BoxArtURL string `json:"boxArtURL"`
}

type twitchStream struct {
	ID              string     `json:"id"`
	Title           string     `json:"title"`
	PreviewImageURL string     `json:"previewImageURL"`
	ViewersCount    int        `json:"viewersCount"`
	CreatedAt       string     `json:"createdAt"`
	Game            twitchGame `json:"game"`
}

type twitchBroadcast struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	StartedAt string     `json:"startedAt"`
	Game      twitchGame `json:"game"`
}

type twitchVideo struct {
	ID string `json:"id"`
}

type twitchUser struct {
	Login           string           `json:"login"`
	DisplayName     string           `json:"displayName"`
	ProfileImageURL string           `json:"profileImageURL"`
	BannerImageURL  string           `json:"bannerImageURL"`
	Stream          *twitchStream    `json:"stream"`
	LastBroadcast   *twitchBroadcast `json:"lastBroadcast"`
	Videos          struct {
		Edges []struct {
			Node twitchVideo `json:"node"`
		} `json:"edges"`
	} `json:"videos"`
}

type twitchGQLError struct {
	Message string `json:"message"`
}

func twitchErrorMessage(errors []twitchGQLError) error {
	if len(errors) == 0 {
		return nil
	}
	message := strings.TrimSpace(errors[0].Message)
	if message == "" {
		message = "unknown API error"
	}
	return fmt.Errorf("Twitch API error: %s", message)
}

type twitchGQLResponse struct {
	Data struct {
		User *twitchUser `json:"user"`
	} `json:"data"`
	Errors []twitchGQLError `json:"errors"`
}

// retryTwitch runs attempt until it succeeds, the failure is not retryable, or
// twitchMaxAttempts is reached. The returned bool reports whether the final
// failure was classified as retryable so callers can choose a fallback path.
func retryTwitch(ctx context.Context, attempt func() (retryAfter time.Duration, retryable bool, err error)) (bool, error) {
	var lastErr error
	var retryable bool
	for n := 0; n < twitchMaxAttempts; n++ {
		retryAfter, attemptRetryable, err := attempt()
		if err == nil {
			return false, nil
		}
		lastErr = err
		retryable = attemptRetryable
		if !retryable || n == twitchMaxAttempts-1 {
			break
		}
		if sleepErr := retry.Sleep(ctx, twitchRetryDelay(n, retryAfter)); sleepErr != nil {
			return false, sleepErr
		}
	}
	return retryable, lastErr
}

// twitchRetryDelay applies the shared exponential backoff and Retry-After clamp.
func twitchRetryDelay(attempt int, retryAfter time.Duration) time.Duration {
	delay := retry.Backoff(attempt, twitchRetryBase, twitchRetryMax)
	if retryAfter > delay {
		delay = retryAfter
	}
	if delay > twitchRetryMax {
		delay = twitchRetryMax
	}
	return delay
}

// newTwitchGQLBody encodes a GraphQL request body.
func newTwitchGQLBody(query string, variables any) ([]byte, error) {
	payload := map[string]any{"query": query}
	if variables != nil {
		payload["variables"] = variables
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("could not prepare the Twitch request")
	}
	return body, nil
}

// postTwitchGQL posts a prepared GraphQL body and normalizes transport, status,
// and body-read handling for both the single-channel and batch clients.
func postTwitchGQL(ctx context.Context, body []byte, referer string) ([]byte, time.Duration, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, twitchGQLURL, bytes.NewReader(body))
	if err != nil {
		return nil, 0, false, errors.New("could not prepare the Twitch request")
	}
	req.Header.Set("Client-ID", twitchWebClientID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Origin", "https://www.twitch.tv")
	req.Header.Set("Referer", referer)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, true, fmt.Errorf("could not reach Twitch: %s: %w", networkErrorText(err), err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, 0, true, fmt.Errorf("could not read the Twitch response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter := retry.AfterFromHeaders(resp.Header.Get("Retry-After"))
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, retryAfter, true, fmt.Errorf("Twitch rate limited the request (HTTP 429)")
		}
		return nil, retryAfter, retryable, fmt.Errorf("Twitch returned HTTP %d", resp.StatusCode)
	}
	return responseBody, 0, false, nil
}

func fetchTwitchChannel(ctx context.Context, login string) (*twitchUser, error) {
	login, err := normalizeTwitchLogin(login)
	if err != nil {
		return nil, err
	}

	var user *twitchUser
	_, err = retryTwitch(ctx, func() (time.Duration, bool, error) {
		var retryAfter time.Duration
		var retryable bool
		var attemptErr error
		user, retryAfter, retryable, attemptErr = fetchTwitchChannelAttempt(ctx, login)
		return retryAfter, retryable, attemptErr
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

func fetchTwitchChannelAttempt(ctx context.Context, login string) (*twitchUser, time.Duration, bool, error) {
	requestBody, err := newTwitchGQLBody(twitchGQLQuery, map[string]string{"login": login})
	if err != nil {
		return nil, 0, false, err
	}
	body, retryAfter, retryable, err := postTwitchGQL(ctx, requestBody, "https://www.twitch.tv/"+login)
	if err != nil {
		return nil, retryAfter, retryable, err
	}

	var parsed twitchGQLResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, 0, false, fmt.Errorf("Twitch returned an invalid response: %w", err)
	}
	if err := twitchErrorMessage(parsed.Errors); err != nil {
		return nil, 0, false, err
	}
	if parsed.Data.User == nil {
		return nil, 0, false, errTwitchChannelNotFound
	}
	if strings.TrimSpace(parsed.Data.User.DisplayName) == "" {
		parsed.Data.User.DisplayName = login
	}
	return parsed.Data.User, 0, false, nil
}

func networkErrorText(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return "request timed out"
		}
		if urlErr.Err != nil {
			return urlErr.Err.Error()
		}
		return "network error"
	}
	return "network error"
}
