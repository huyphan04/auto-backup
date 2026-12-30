package notifier

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"

	"auto-backup/internal/domain"
)

const defaultTelegramAPIRoot = "https://api.telegram.org"

type TelegramNotifier struct {
	apiRoot    string
	httpClient *http.Client
}

func NewTelegram() *TelegramNotifier {
	return NewTelegramWithRoot(defaultTelegramAPIRoot)
}

func NewTelegramWithRoot(apiRoot string) *TelegramNotifier {
	if strings.TrimSpace(apiRoot) == "" {
		apiRoot = defaultTelegramAPIRoot
	}
	return &TelegramNotifier{
		apiRoot:    strings.TrimRight(apiRoot, "/"),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (t *TelegramNotifier) Name() string {
	return "telegram"
}

func (t *TelegramNotifier) Enabled(env domain.EnvMap) bool {
	return env.Bool("TELEGRAM_ENABLED", false)
}

type telegramPayload struct {
	ChatID                string `json:"chat_id"`
	Text                  string `json:"text"`
	ParseMode             string `json:"parse_mode"`
	DisableWebPagePreview bool   `json:"disable_web_page_preview"`
}

func (t *TelegramNotifier) Notify(env domain.EnvMap, report domain.BackupReport) error {
	botToken := strings.TrimSpace(env.Get("TELEGRAM_BOT_TOKEN"))
	chatID := strings.TrimSpace(env.Get("TELEGRAM_CHAT_ID"))
	if botToken == "" || chatID == "" {
		return fmt.Errorf("TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID are required when TELEGRAM_ENABLED=true")
	}

	text := buildTelegramHTML(report)
	bodyBytes, err := json.Marshal(telegramPayload{
		ChatID:                chatID,
		Text:                  text,
		ParseMode:             "HTML",
		DisableWebPagePreview: true,
	})
	if err != nil {
		return err
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", t.apiRoot, botToken)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return sanitizeHTTPError(err, botToken)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return sanitizeHTTPError(err, botToken)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(respBody, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !parsed.OK {
		desc := strings.TrimSpace(parsed.Description)
		if desc == "" {
			desc = strings.TrimSpace(string(respBody))
		}
		return fmt.Errorf("Telegram sendMessage HTTP %d: %s", resp.StatusCode, redactSecrets(desc, botToken))
	}
	return nil
}

func buildTelegramHTML(report domain.BackupReport) string {
	header := "✅ <b>BACKUP THÀNH CÔNG</b>"
	statusLabel := "Thành công"
	if report.Status == domain.BackupStatusFailed {
		header = "❌ <b>BACKUP LỖI</b>"
		statusLabel = "Lỗi"
	}
	if report.IsTest {
		header = "🔔 <b>[TEST]</b> " + header
	}

	serverName := strings.TrimSpace(report.ServerName)
	if serverName == "" {
		serverName = "unknown"
	}
	serverIP := strings.TrimSpace(report.ServerIP)
	if serverIP == "" {
		serverIP = "unknown"
	}

	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\n• <b>Trạng thái:</b> ")
	b.WriteString(html.EscapeString(statusLabel))
	b.WriteString("\n• <b>Server:</b> <code>")
	b.WriteString(html.EscapeString(truncateRunes(serverName, 200)))
	b.WriteString("</code>")
	b.WriteString("\n• <b>IP Server:</b> <code>")
	b.WriteString(html.EscapeString(truncateRunes(serverIP, 100)))
	b.WriteString("</code>")
	b.WriteString("\n• <b>Thời gian backup:</b> ")
	b.WriteString(html.EscapeString(domain.FormatBackupTime(report.StartedAt, report.Duration)))

	b.WriteString("\n• <b>BACKUP_FILE_NAME:</b>")
	fileLines := domain.FormatArtifactLines(report.Artifacts, report.BaseName)
	filesJoined := truncateRunes(strings.Join(fileLines, "\n"), 1200)
	for _, line := range strings.Split(filesJoined, "\n") {
		b.WriteString("\n  - <code>")
		b.WriteString(html.EscapeString(line))
		b.WriteString("</code>")
	}

	if len(report.Targets) > 0 {
		b.WriteString("\n• <b>Đích lưu trữ:</b> ")
		b.WriteString(html.EscapeString(truncateRunes(strings.Join(report.Targets, ", "), 300)))
	}
	if len(report.Errors) > 0 {
		b.WriteString("\n• <b>Chi tiết lỗi:</b>\n<pre>")
		b.WriteString(html.EscapeString(truncateRunes(strings.Join(report.Errors, "\n"), 1200)))
		b.WriteString("</pre>")
	}
	if len(report.Warnings) > 0 {
		b.WriteString("\n• <b>Cảnh báo:</b>\n<pre>")
		b.WriteString(html.EscapeString(truncateRunes(strings.Join(report.Warnings, "\n"), 800)))
		b.WriteString("</pre>")
	}
	return b.String()
}
