package notifier

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"auto-backup/internal/usecase"
)

func All() []usecase.Notifier {
	return []usecase.Notifier{
		NewDiscord(),
		NewTelegram(),
	}
}

func sanitizeHTTPError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		msg = fmt.Sprintf("%s: %v", urlErr.Op, urlErr.Err)
	}
	return errors.New(redactSecrets(msg, secrets...))
}

func redactSecrets(msg string, secrets ...string) string {
	out := msg
	for _, s := range secrets {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			out = strings.ReplaceAll(out, trimmed, "***")
		}
	}
	return out
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
