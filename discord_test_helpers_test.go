package main

import "context"

// testDiscordLimiter gives tests one process-local limiter without exposing a
// reassignable singleton in production code.
var testDiscordLimiter = newDiscordRateLimiter()

func postDiscord(webhookURL string, payload discordWebhookPayload) (discordPostResult, error) {
	return postDiscordContextWithOptions(testDiscordLimiter, context.Background(), webhookURL, payload, discordWebhookOptions{})
}
