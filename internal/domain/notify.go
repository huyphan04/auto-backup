package domain

import (
	"fmt"
	"strings"
	"time"
)

type BackupStatus string

const (
	BackupStatusSuccess BackupStatus = "success"
	BackupStatusFailed  BackupStatus = "failed"
)

type BackupArtifact struct {
	Source   string
	FileName string
	Size     int64
}

type BackupReport struct {
	Status     BackupStatus
	ServerName string
	BaseName   string
	ServerIP   string
	StartedAt  time.Time
	FinishedAt time.Time
	Duration   time.Duration
	Artifacts  []BackupArtifact
	Targets    []string
	Warnings   []string
	Errors     []string
	IsTest     bool
}

func ResolveServerLabel(env EnvMap, baseName string) string {
	return FirstNonEmpty(
		env.Get("SERVER_NAME"),
		env.Get("BACKUP_PROJECT_NAME"),
		baseName,
		"unknown",
	)
}

func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Hour {
		mins := int(d / time.Minute)
		secs := int((d % time.Minute) / time.Second)
		return fmt.Sprintf("%dm %02ds", mins, secs)
	}
	hrs := int(d / time.Hour)
	mins := int((d % time.Hour) / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dh %02dm %02ds", hrs, mins, secs)
}

func FormatBackupTime(startedAt time.Time, d time.Duration) string {
	return fmt.Sprintf("%s (%s)", startedAt.Format("2006-01-02 15:04:05 MST"), FormatDuration(d))
}

func FormatArtifactLines(artifacts []BackupArtifact, fallbackBase string) []string {
	if len(artifacts) == 0 {
		base := strings.TrimSpace(fallbackBase)
		if base == "" {
			base = "backup"
		}
		return []string{fmt.Sprintf("%s (chưa tạo được file)", base)}
	}

	lines := make([]string, 0, len(artifacts))
	for _, a := range artifacts {
		if a.Size > 0 {
			lines = append(lines, fmt.Sprintf("%s (%s)", a.FileName, HumanSize(a.Size)))
		} else {
			lines = append(lines, a.FileName)
		}
	}
	return lines
}
