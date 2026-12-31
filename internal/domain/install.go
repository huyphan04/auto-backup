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
ExecStart=__INSTALL_DIR__/auto-backup run
`

const TimerTemplate = `[Unit]
Description=Run __PROJECT_NAME__ backup every __INTERVAL_HOURS__ hour(s)

[Timer]
OnCalendar=*-*-* 00/__INTERVAL_HOURS__:00:00
Persistent=true
RandomizedDelaySec=60

[Install]
WantedBy=timers.target
`

const DefaultEnvExample = `# Local configuration for auto-backup (.env)
# Keep permissions at 600 (chmod 600 .env) and never commit this file.

# --- Server ---
SERVER_NAME=
SERVER_IP=
BACKUP_PROJECT_NAME=
BACKUP_DIR=/opt/auto-backup/dumps
RETENTION_HOURS=168
LOG_FILE=/var/log/auto-backup.log

# --- PostgreSQL ---
POSTGRES_ENABLED=false
POSTGRES_NAME=
POSTGRES_HOST=127.0.0.1
POSTGRES_PORT=5432
POSTGRES_USER=
POSTGRES_PASS=
POSTGRES_DATABASE=
PG_DUMP_BIN=pg_dump

# --- MySQL / MariaDB ---
MYSQL_ENABLED=false
MYSQL_NAME=
MYSQL_HOST=127.0.0.1
MYSQL_PORT=3306
MYSQL_USER=
MYSQL_PASS=
MYSQL_DATABASE=
MYSQL_DUMP_BIN=mysqldump

# --- MongoDB ---
MONGO_ENABLED=false
MONGO_NAME=
MONGO_URI=
MONGO_HOST=127.0.0.1
MONGO_PORT=27017
MONGO_USER=
MONGO_PASS=
MONGO_AUTH_DB=admin
MONGO_DATABASE=
MONGO_DUMP_BIN=mongodump

# --- Nginx (SSL files/dirs always excluded) ---
NGINX_ENABLED=true
NGINX_CONFIG_DIR=/etc/nginx
NGINX_EXCLUDE=

# --- Azure AD / Microsoft Graph ---
TENANT_ID=
CLIENT_ID=
CLIENT_SECRET=

# --- SharePoint ---
SHAREPOINT_ENABLED=false
SHAREPOINT_HOSTNAME=
SHAREPOINT_SITE_PATH=
SHAREPOINT_FOLDER=

# --- OneDrive ---
ONEDRIVE_ENABLED=false
ONEDRIVE_USER=
ONEDRIVE_DRIVE_ID=
ONEDRIVE_FOLDER=AutoBackup

# --- Discord Notification ---
DISCORD_ENABLED=false
DISCORD_WEBHOOK_URL=

# --- Telegram Notification ---
TELEGRAM_ENABLED=false
TELEGRAM_BOT_TOKEN=
TELEGRAM_CHAT_ID=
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
