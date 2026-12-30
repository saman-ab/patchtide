// Package notify sends a report to chat services and webhooks.
package notify

import (
	"context"
	"errors"
	"fmt"

	"github.com/saman-ab/patchtide/internal/config"
	"github.com/saman-ab/patchtide/internal/web"
)

// TelegramAPI is a variable for the tests.
var TelegramAPI = "https://api.telegram.org"

// Enabled reports whether any destination is configured.
func Enabled(c *config.Config) bool {
	return c.WebhookURL != "" || c.SlackURL != "" || c.DiscordURL != "" || c.TelegramToken != ""
}

// Send delivers a message to every configured destination. The generic webhook
// also receives the structured report.
func Send(ctx context.Context, c *config.Config, text string, report any) error {
	var errs []error
	try := func(name string, enabled bool, url string, body any) {
		if !enabled {
			return
		}
		if err := web.PostJSON(ctx, url, body); err != nil {
			errs = append(errs, fmt.Errorf("%s notification: %w", name, err))
		}
	}
	try("webhook", c.WebhookURL != "", c.WebhookURL, map[string]any{"text": text, "report": report})
	try("Slack", c.SlackURL != "", c.SlackURL, map[string]string{"text": text})
	try("Discord", c.DiscordURL != "", c.DiscordURL, map[string]any{
		"content": truncate(text, 2000),
		// Package names must never ping anyone.
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	try("Telegram", c.TelegramToken != "", TelegramAPI+"/bot"+c.TelegramToken+"/sendMessage",
		map[string]any{"chat_id": c.TelegramChat, "text": truncate(text, 4096), "disable_web_page_preview": true})
	return errors.Join(errs...)
}

func truncate(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-3]) + "..."
}
