package notifier

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"auto-backup/internal/domain"
)

const (
	discordColorSuccess = 0x2ECC71
	discordColorFailed  = 0xE74C3C
	discordMaxFieldLen  = 1000
)

var allowedDiscordHosts = map[string]bool{
	"discord.com":        true,
	"discordapp.com":     true,
	"ptb.discord.com":    true,
	"canary.discord.com": true,
}

type DiscordNotifier struct {
	httpClient  *http.Client
	allowAnyURL bool
}

func NewDiscord() *DiscordNotifier {
	return &DiscordNotifier{
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// NewDiscordWithAllowAnyURL permits non-Discord/HTTP webhook URLs for local tests.
func NewDiscordWithAllowAnyURL() *DiscordNotifier {
	return &DiscordNotifier{
		httpClient:  &http.Client{Timeout: 15 * time.Second},
		allowAnyURL: true,
	}
}

func (d *DiscordNotifier) validateWebhookURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid DISCORD_WEBHOOK_URL")
	}
	if d.allowAnyURL {
		if !strings.EqualFold(parsed.Scheme, "https") && !strings.EqualFold(parsed.Scheme, "http") {
			return fmt.Errorf("DISCORD_WEBHOOK_URL must use http:// or https://")
		}
		return nil
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("DISCORD_WEBHOOK_URL must use https://")
	}
	if !allowedDiscordHosts[strings.ToLower(parsed.Hostname())] {
		return fmt.Errorf("DISCORD_WEBHOOK_URL host %q is not an allowed Discord webhook host", parsed.Hostname())
	}
	return nil
}

func (d *DiscordNotifier) Name() string {
	return "discord"
}

func (d *DiscordNotifier) Enabled(env domain.EnvMap) bool {
	return env.Bool("DISCORD_ENABLED", false)
}

type discordField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

type discordEmbed struct {
	Title     string         `json:"title"`
	Color     int            `json:"color"`
	Fields    []discordField `json:"fields"`
	Timestamp string         `json:"timestamp,omitempty"`
}

type discordPayload struct {
	Embeds []discordEmbed `json:"embeds"`
}

func (d *DiscordNotifier) Notify(env domain.EnvMap, report domain.BackupReport) error {
	webhookURL := strings.TrimSpace(env.Get("DISCORD_WEBHOOK_URL"))
	if webhookURL == "" {
		return fmt.Errorf("DISCORD_WEBHOOK_URL is required when DISCORD_ENABLED=true")
	}
	if err := d.validateWebhookURL(webhookURL); err != nil {
		return err
	}

	title := "✅ Backup Thành Công"
	statusLabel := "Thành công"
	color := discordColorSuccess
	if report.Status == domain.BackupStatusFailed {
		title = "❌ Backup Lỗi"
		statusLabel = "Lỗi"
		color = discordColorFailed
	}
	if report.IsTest {
		title = "🔔 [TEST] " + title
	}

	serverName := strings.TrimSpace(report.ServerName)
	if serverName == "" {
		serverName = "unknown"
	}
	serverIP := strings.TrimSpace(report.ServerIP)
	if serverIP == "" {
		serverIP = "unknown"
	}

	fileLines := domain.FormatArtifactLines(report.Artifacts, report.BaseName)
	formattedFiles := make([]string, 0, len(fileLines))
	for _, line := range fileLines {
		formattedFiles = append(formattedFiles, "• `"+line+"`")
	}

	fields := []discordField{
		{Name: "Trạng thái", Value: statusLabel, Inline: true},
		{Name: "Server", Value: truncateRunes(serverName, discordMaxFieldLen), Inline: true},
		{Name: "IP Server", Value: "`" + truncateRunes(serverIP, 200) + "`", Inline: true},
		{Name: "Thời gian backup", Value: domain.FormatBackupTime(report.StartedAt, report.Duration), Inline: false},
		{Name: "BACKUP_FILE_NAME", Value: truncateRunes(strings.Join(formattedFiles, "\n"), discordMaxFieldLen), Inline: false},
	}

	if len(report.Targets) > 0 {
		fields = append(fields, discordField{
			Name:   "Đích lưu trữ",
			Value:  truncateRunes(strings.Join(report.Targets, ", "), discordMaxFieldLen),
			Inline: false,
		})
	}
	if len(report.Errors) > 0 {
		fields = append(fields, discordField{
			Name:   "Chi tiết lỗi",
			Value:  truncateRunes(strings.Join(report.Errors, "\n"), discordMaxFieldLen),
			Inline: false,
		})
	}
	if len(report.Warnings) > 0 {
		fields = append(fields, discordField{
			Name:   "Cảnh báo",
			Value:  truncateRunes(strings.Join(report.Warnings, "\n"), discordMaxFieldLen),
			Inline: false,
		})
	}

	embed := discordEmbed{
		Title:  title,
		Color:  color,
		Fields: fields,
	}
	if !report.FinishedAt.IsZero() {
		embed.Timestamp = report.FinishedAt.UTC().Format(time.RFC3339)
	}

	bodyBytes, err := json.Marshal(discordPayload{Embeds: []discordEmbed{embed}})
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, webhookURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return sanitizeHTTPError(err, webhookURL)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return sanitizeHTTPError(err, webhookURL)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Discord webhook HTTP %d: %s", resp.StatusCode, redactSecrets(strings.TrimSpace(string(respBody)), webhookURL))
	}
	return nil
}
