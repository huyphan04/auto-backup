package dumper

import (
	"fmt"
	"os"
	"os/exec"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type PostgresDumper struct{}

func NewPostgres() *PostgresDumper { return &PostgresDumper{} }

func (d *PostgresDumper) Name() string { return "postgres" }

func listPostgresDatabases(inst domain.PostgresInstance) ([]string, error) {
	psqlBin, ok := resolveCompanionBin(inst.DumpBin, "psql")
	if !ok {
		return nil, fmt.Errorf("psql is required when using %s=* (install postgresql-client or list database names explicitly)", domain.InstanceKey("POSTGRES", inst.Index, "DATABASE"))
	}

	var args []string
	if inst.Host != "" {
		args = append(args, "-h", inst.Host)
	}
	if inst.Port != "" {
		args = append(args, "-p", inst.Port)
	}
	if inst.User != "" {
		args = append(args, "-U", inst.User)
	}
	args = append(args, "-d", "postgres", "-AtXq", "-c", "SELECT datname FROM pg_database WHERE datistemplate = false ORDER BY datname;")

	cmd := exec.Command(psqlBin, args...)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+inst.Pass)
	discovered, err := runQueryCommand(cmd, "psql")
	if err != nil {
		return nil, err
	}
	return filterDiscoveredDBs(discovered, inst.Databases, domain.IsPostgresSystemDB), nil
}

func (d *PostgresDumper) Dump(req domain.DumpRequest, log usecase.Logger) []usecase.DumpOutput {
	instances := domain.ResolvePostgresInstances(req.Env)
	if len(instances) == 0 {
		instances = []domain.PostgresInstance{domain.PrimaryPostgresInstance(req.Env)}
	}

	if err := os.MkdirAll(req.BackupDir, 0o700); err != nil {
		return []usecase.DumpOutput{{
			Target: "postgres",
			Err:    fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err),
		}}
	}

	var outputs []usecase.DumpOutput
	usedNames := make(map[string]int)

	for _, inst := range instances {
		isSingleUnlabeled := len(instances) == 1 && inst.Index == 1 && inst.Tag == ""
		if err := domain.ValidateDumpBin("postgres", inst.DumpBin); err != nil {
			outputs = append(outputs, usecase.DumpOutput{
				Target: domain.FormatTargetLabel("postgres", inst.Tag, "", isSingleUnlabeled),
				Err:    err,
			})
			continue
		}
		if !inst.Wildcard && len(inst.Databases) == 0 {
			dbKey := domain.InstanceKey("POSTGRES", inst.Index, "DATABASE")
			outputs = append(outputs, usecase.DumpOutput{
				Target: domain.FormatTargetLabel("postgres", inst.Tag, "", isSingleUnlabeled),
				Err:    fmt.Errorf("%s is required", dbKey),
			})
			continue
		}

		dbs := inst.Databases
		if inst.Wildcard {
			instTarget := domain.FormatTargetLabel("postgres", inst.Tag, "", isSingleUnlabeled)
			log.Log("dump", fmt.Sprintf("Discovering PostgreSQL databases for %s", instTarget))
			discovered, err := listPostgresDatabases(inst)
			if err != nil {
				log.Log("dump", fmt.Sprintf("ERROR: %s database discovery failed: %v", instTarget, err))
				outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
				continue
			}
			if len(discovered) == 0 {
				outputs = append(outputs, usecase.DumpOutput{
					Target: instTarget,
					Err:    fmt.Errorf("no user databases found on %s (system databases template0, template1, postgres are excluded by *)", instTarget),
				})
				continue
			}
			dbs = discovered
		}

		for _, pgDB := range dbs {
			legacySingle := isSingleUnlabeled && !inst.Wildcard && len(dbs) == 1
			target := domain.FormatTargetLabel("postgres", inst.Tag, pgDB, legacySingle)
			if err := domain.ValidateDatabaseName(pgDB); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: target, Err: err})
				continue
			}
			project, fileName := "", domain.BackupFileName(req.BaseName, "postgres", req.Timestamp, ".sql.gz")
			if !legacySingle {
				project = domain.ResolveProject(inst.Label, inst.Tag, pgDB)
				fileName = domain.ProjectFileName(project, "postgres", pgDB, req.Timestamp, ".sql.gz")
			}
			dumpFile := uniqueDumpPath(req.BackupDir, fileName, usedNames)
			log.Log("dump", fmt.Sprintf("Starting backup of database '%s' (%s)", pgDB, target))

			var args []string
			if inst.Host != "" {
				args = append(args, "-h", inst.Host)
			}
			if inst.Port != "" {
				args = append(args, "-p", inst.Port)
			}
			if inst.User != "" {
				args = append(args, "-U", inst.User)
			}
			args = append(args, "-d", pgDB)

			cmd := exec.Command(inst.DumpBin, args...)
			cmd.Env = append(os.Environ(), "PGPASSWORD="+inst.Pass)

			if err := runDumpCommand(log, "dump", "pg_dump", cmd, dumpFile, true); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: target, Err: err})
				continue
			}
			outputs = append(outputs, usecase.DumpOutput{Target: target, Project: project, FilePath: dumpFile})
		}
	}

	return outputs
}
