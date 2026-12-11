// Package main implements Twitch Live to Discord, a single-binary local app
// that monitors Twitch and posts alerts to Discord webhooks.
//
// Export policy: identifiers are exported only when they are part of the JSON
// dashboard contract, a platform seam, or a constructor used by another file
// family. Internal collaborators (deliveryLog, discordRateLimiter, secret.Store,
// dashboardServer, import parsers) stay unexported. New code should default to
// unexported and only export a type when a caller outside its file family needs
// it or it appears in an API payload.
package main
