package dumper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type MySQLDumper struct{}

func NewMySQL() *MySQLDumper { return &MySQLDumper{} }

func (d *MySQLDumper) Name() string { return "mysql" }

func WriteMySQLDefaultsFile(host, port, user, pass string) (string, error) {
	f, err := os.CreateTemp("", "auto-backup-mysql-*.cnf")
	if err != nil {
		return "", fmt.Errorf("failed to create mysql defaults file: %w", err)
	}
	name := f.Name()

	var b strings.Builder
	b.WriteString("[client]\n")
	if host != "" {
		fmt.Fprintf(&b, "host=%s\n", host)
	}
	if port != "" {
		fmt.Fprintf(&b, "port=%s\n", port)
	}
	if user != "" {
		fmt.Fprintf(&b, "user=%s\n", user)
	}
	if pass != "" {
		fmt.Fprintf(&b, "password=%s\n", domain.EscapeOptionQuoted(pass))
	}

	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func listMySQLDatabases(inst domain.MySQLInstance, defaultsFile string) ([]string, error) {
	candidates := []string{"mysql", "mariadb"}
	if strings.Contains(strings.ToLower(filepath.Base(inst.DumpBin)), "mariadb") {
		candidates = []string{"mariadb", "mysql"}
	}
	clientBin, ok := resolveCompanionBin(inst.DumpBin, candidates...)
	if !ok {
		return nil, fmt.Errorf("mysql or mariadb client is required when using %s=* (install mysql-client/mariadb-client or list database names explicitly)", domain.InstanceKey("MYSQL", inst.Index, "DATABASE"))
	}

	cmd := exec.Command(
		clientBin,
		"--defaults-extra-file="+defaultsFile,
		"--batch",
		"--skip-column-names",
		"-e", "SHOW DATABASES;",
	)
	discovered, err := runQueryCommand(cmd, filepath.Base(clientBin))
	if err != nil {
		return nil, err
	}
	return filterDiscoveredDBs(discovered, inst.Databases, domain.IsMySQLSystemDB), nil
}

func (d *MySQLDumper) Dump(req domain.DumpRequest, log usecase.Logger) []usecase.DumpOutput {
	instances := domain.ResolveMySQLInstances(req.Env)
	if len(instances) == 0 {
		instances = []domain.MySQLInstance{domain.PrimaryMySQLInstance(req.Env)}
	}

	if err := os.MkdirAll(req.BackupDir, 0o700); err != nil {
		return []usecase.DumpOutput{{
			Target: "mysql",
			Err:    fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err),
		}}
	}

	var outputs []usecase.DumpOutput
	usedNames := make(map[string]int)

	for _, inst := range instances {
		isSingleUnlabeled := len(instances) == 1 && inst.Index == 1 && inst.Tag == ""
		instTarget := domain.FormatTargetLabel("mysql", inst.Tag, "", isSingleUnlabeled)
		if err := domain.ValidateDumpBin("mysql", inst.DumpBin); err != nil {
			outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
			continue
		}
		if !inst.Wildcard && len(inst.Databases) == 0 {
			dbKey := domain.InstanceKey("MYSQL", inst.Index, "DATABASE")
			outputs = append(outputs, usecase.DumpOutput{
				Target: instTarget,
				Err:    fmt.Errorf("%s is required", dbKey),
			})
			continue
		}

		defaultsFile, err := WriteMySQLDefaultsFile(inst.Host, inst.Port, inst.User, inst.Pass)
		if err != nil {
			outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
			continue
		}

		dbs := inst.Databases
		if inst.Wildcard {
			log.Log("mysql", fmt.Sprintf("Discovering MySQL databases for %s", instTarget))
			discovered, err := listMySQLDatabases(inst, defaultsFile)
			if err != nil {
				_ = os.Remove(defaultsFile)
				log.Log("mysql", fmt.Sprintf("ERROR: %s database discovery failed: %v", instTarget, err))
				outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
				continue
			}
			if len(discovered) == 0 {
				_ = os.Remove(defaultsFile)
				outputs = append(outputs, usecase.DumpOutput{
					Target: instTarget,
					Err:    fmt.Errorf("no user databases found on %s", instTarget),
				})
				continue
			}
			dbs = discovered
		}

		for _, mysqlDB := range dbs {
			legacySingle := isSingleUnlabeled && !inst.Wildcard && len(dbs) == 1
			target := domain.FormatTargetLabel("mysql", inst.Tag, mysqlDB, legacySingle)
			if err := domain.ValidateDatabaseName(mysqlDB); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: target, Err: err})
				continue
			}
			project, fileName := "", domain.BackupFileName(req.BaseName, "mysql", req.Timestamp, ".sql.gz")
			if !legacySingle {
				project = domain.ResolveProject(inst.Label, inst.Tag, mysqlDB)
				fileName = domain.ProjectFileName(project, "mysql", mysqlDB, req.Timestamp, ".sql.gz")
			}
			dumpFile := uniqueDumpPath(req.BackupDir, fileName, usedNames)
			log.Log("mysql", fmt.Sprintf("Starting backup of MySQL database '%s' (%s)", mysqlDB, target))

			cmd := exec.Command(inst.DumpBin, domain.BuildMySQLArgs(defaultsFile, mysqlDB)...)
			if err := runDumpCommand(log, "mysql", "mysqldump", cmd, dumpFile, true); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: target, Err: err})
				continue
			}
			outputs = append(outputs, usecase.DumpOutput{Target: target, Project: project, FilePath: dumpFile})
		}

		_ = os.Remove(defaultsFile)
	}

	return outputs
}
