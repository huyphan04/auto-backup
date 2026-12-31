package notifier

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"auto-backup/internal/domain"
)

func sampleReport(status domain.BackupStatus) domain.BackupReport {
	start := time.Date(2026, 12, 30, 23, 23, 8, 0, time.UTC)
	return domain.BackupReport{
		Status:     status,
		ServerName: "vps-app-prod",
		BaseName:   "scorex",
		ServerIP:   "10.20.30.40",
		StartedAt:  start,
		FinishedAt: start.Add(4200 * time.Millisecond),
		Duration:   4200 * time.Millisecond,
		Artifacts: []domain.BackupArtifact{
			{Source: "postgres", FileName: "scorex_1123PM_30_12_2026.sql.gz", Size: 1024 * 1024 * 5},
			{Source: "nginx", FileName: "scorex_nginx_1123PM_30_12_2026.tar.gz", Size: 4096},
		},
		Targets: []string{"SharePoint", "OneDrive"},
	}
}

func TestDiscordNotifierSuccessAndFailure(t *testing.T) {
	var received discordPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &received); err != nil {
			t.Errorf("invalid discord json: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	n := NewDiscordWithAllowAnyURL()
	env := domain.EnvMap{
		"DISCORD_ENABLED":     "true",
		"DISCORD_WEBHOOK_URL": srv.URL + "/api/webhooks/123/secret-webhook-tok",
	}
	if !n.Enabled(env) {
		t.Fatal("expected DiscordNotifier enabled")
	}

	rep := sampleReport(domain.BackupStatusSuccess)
	if err := n.Notify(env, rep); err != nil {
		t.Fatalf("unexpected notify error: %v", err)
	}
	if len(received.Embeds) != 1 {
		t.Fatalf("expected 1 embed, got %d", len(received.Embeds))
	}
	emb := received.Embeds[0]
	if emb.Color != discordColorSuccess {
		t.Errorf("expected green color %d, got %d", discordColorSuccess, emb.Color)
	}
	rawJSON, _ := json.Marshal(emb)
	payloadStr := string(rawJSON)
	for _, want := range []string{"Thành công", "vps-app-prod", "10.20.30.40", "2026-12-30 23:23:08 UTC (4.2s)", "scorex_1123PM_30_12_2026.sql.gz (5.0M)"} {
		if !strings.Contains(payloadStr, want) {
			t.Errorf("discord payload missing %q:\n%s", want, payloadStr)
		}
	}

	failRep := sampleReport(domain.BackupStatusFailed)
	failRep.Artifacts = nil
	failRep.Errors = []string{"postgres: pg_dump connection refused"}
	if err := n.Notify(env, failRep); err != nil {
		t.Fatalf("unexpected notify error on failure report: %v", err)
	}
	if received.Embeds[0].Color != discordColorFailed {
		t.Errorf("expected red color on failure")
	}
	rawFail, _ := json.Marshal(received.Embeds[0])
	for _, want := range []string{"Lỗi", "scorex (chưa tạo được file)", "pg_dump connection refused"} {
		if !strings.Contains(string(rawFail), want) {
			t.Errorf("discord fail payload missing %q:\n%s", want, string(rawFail))
		}
	}
}

func TestTelegramNotifierGroupMessageAndHTMLEscaping(t *testing.T) {
	var gotPath string
	var gotPayload telegramPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer srv.Close()

	n := NewTelegramWithRoot(srv.URL)
	env := domain.EnvMap{
		"TELEGRAM_ENABLED":   "true",
		"TELEGRAM_BOT_TOKEN": "999888:AA_secret_bot_token",
		"TELEGRAM_CHAT_ID":   "-1001234567890",
	}
	rep := sampleReport(domain.BackupStatusFailed)
	rep.Errors = []string{"mysql: error near '<password>&token'"}

	if err := n.Notify(env, rep); err != nil {
		t.Fatalf("telegram notify failed: %v", err)
	}
	if gotPath != "/bot999888:AA_secret_bot_token/sendMessage" {
		t.Errorf("unexpected request path: %s", gotPath)
	}
	if gotPayload.ChatID != "-1001234567890" || gotPayload.ParseMode != "HTML" {
		t.Errorf("unexpected chat_id or parse_mode: %+v", gotPayload)
	}
	for _, want := range []string{
		"BACKUP LỖI",
		"10.20.30.40",
		"2026-12-30 23:23:08 UTC (4.2s)",
		"scorex_1123PM_30_12_2026.sql.gz (5.0M)",
		"&lt;password&gt;&amp;token",
	} {
		if !strings.Contains(gotPayload.Text, want) {
			t.Errorf("telegram text missing %q:\n%s", want, gotPayload.Text)
		}
	}
}

func TestNotifiersRedactSecretsOnNetworkFailure(t *testing.T) {
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	secretWebhook := closedURL + "/api/webhooks/999/SUPER_SECRET_DISCORD_TOKEN"
	dErr := NewDiscordWithAllowAnyURL().Notify(domain.EnvMap{
		"DISCORD_ENABLED":     "true",
		"DISCORD_WEBHOOK_URL": secretWebhook,
	}, sampleReport(domain.BackupStatusSuccess))
	if dErr == nil {
		t.Fatal("expected connection error for discord")
	}
	if strings.Contains(dErr.Error(), "SUPER_SECRET_DISCORD_TOKEN") {
		t.Errorf("discord error leaked secret webhook URL: %v", dErr)
	}

	secretBotToken := "111222:SUPER_SECRET_TELEGRAM_BOT_TOKEN"
	tErr := NewTelegramWithRoot(closedURL).Notify(domain.EnvMap{
		"TELEGRAM_ENABLED":   "true",
		"TELEGRAM_BOT_TOKEN": secretBotToken,
		"TELEGRAM_CHAT_ID":   "-100999",
	}, sampleReport(domain.BackupStatusSuccess))
	if tErr == nil {
		t.Fatal("expected connection error for telegram")
	}
	if strings.Contains(tErr.Error(), secretBotToken) {
		t.Errorf("telegram error leaked bot token: %v", tErr)
	}
}

func TestHostIPResolver(t *testing.T) {
	r := NewHostIPResolver()
	if got := r.ResolveServerIP(domain.EnvMap{"SERVER_IP": "203.0.113.55"}); got != "203.0.113.55" {
		t.Errorf("expected explicit SERVER_IP, got %q", got)
	}
	if got := r.ResolveServerIP(domain.EnvMap{}); strings.TrimSpace(got) == "" {
		t.Error("expected non-empty fallback IP")
	}
}

func TestDiscordNotifierRejectsInsecureAndNonDiscordURLs(t *testing.T) {
	n := NewDiscord()
	rep := sampleReport(domain.BackupStatusSuccess)

	if err := n.Notify(domain.EnvMap{
		"DISCORD_ENABLED":     "true",
		"DISCORD_WEBHOOK_URL": "http://discord.com/api/webhooks/1/tok",
	}, rep); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Errorf("expected https error, got: %v", err)
	}

	if err := n.Notify(domain.EnvMap{
		"DISCORD_ENABLED":     "true",
		"DISCORD_WEBHOOK_URL": "https://169.254.169.254/latest/meta-data",
	}, rep); err == nil || !strings.Contains(err.Error(), "not an allowed Discord") {
		t.Errorf("expected disallowed host error, got: %v", err)
	}
}
