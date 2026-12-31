package domain

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	DefaultLogFile    = "/var/log/auto-backup.log"
	DefaultBackupDir  = "/opt/auto-backup/dumps"
	DefaultInstallDir = "/opt/auto-backup"
	DefaultUnitName   = "auto-backup"
	DefaultUser       = "backup_user"
	DefaultIntervalH  = "4"
	SystemdUnitDir    = "/etc/systemd/system"
)

const ServiceTemplate = `[Unit]
Description=__PROJECT_NAME__ database/nginx backup and SharePoint upload
Wants=network-online.target
After=network-online.target docker.service postgresql.service mysql.service mongod.service nginx.service

[Service]
Type=oneshot
User=__SERVICE_USER__
Group=__SERVICE_USER__
ExecStart=__INSTALL_DIR__/auto-backup run --scheduled
`

const TimerTemplate = `[Unit]
Description=Check __PROJECT_NAME__ backup schedule every hour (interval controlled by BACKUP_INTERVAL_HOURS)

[Timer]
OnCalendar=*-*-* *:00:00
Persistent=true
RandomizedDelaySec=60

[Install]
WantedBy=timers.target
`

const DefaultEnvExample = `# Bootstrap configuration for auto-backup (Google Sheet sync mode)
# All database (PostgreSQL, MySQL, MongoDB) and nginx settings must be declared
# in the Google Sheet tab below. Any POSTGRES_*/PG_*/MYSQL_*/MONGO_*/NGINX_*
# or BACKUP_PROJECT_NAME/BACKUP_FILE_NAME keys placed here are ignored.
GSHEET_SYNC_URL=
GSHEET_CLIENT_ID=
GSHEET_SYNC_TOKEN=
GSHEET_WORKSHEET=
`

var leftoverPlaceholderRe = regexp.MustCompile(`__[A-Z_]+__`)

type Installation struct {
	InstallDir  string
	LogFile     string
	ServiceUser string
	UnitService string
	UnitTimer   string
}

func RenderUnit(tmpl string) string {
	r := strings.NewReplacer(
		"__PROJECT_NAME__", DefaultUnitName,
		"__SERVICE_USER__", DefaultUser,
		"__INSTALL_DIR__", DefaultInstallDir,
		"__INTERVAL_HOURS__", DefaultIntervalH,
	)
	return r.Replace(tmpl)
}

func HasLeftoverPlaceholder(rendered string) bool {
	return leftoverPlaceholderRe.MatchString(rendered)
}

func RenderInstallManifest(installDir, backupDir, logFile, user, unitName string) string {
	return fmt.Sprintf(
		"# Written by auto-backup install — consumed by auto-backup uninstall.\n"+
			"INSTALL_DIR=%s\nBACKUP_DIR=%s\nLOG_FILE=%s\nSERVICE_USER=%s\nUNIT_SERVICE=%s.service\nUNIT_TIMER=%s.timer\n",
		installDir,
		backupDir,
		logFile,
		user,
		unitName,
		unitName,
	)
}
