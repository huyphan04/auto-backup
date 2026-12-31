package dumper

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type MongoDumper struct{}

func NewMongo() *MongoDumper { return &MongoDumper{} }

func (d *MongoDumper) Name() string { return "mongo" }

func WriteMongoConfigFile(uri, pass string) (string, error) {
	if uri == "" && pass == "" {
		return "", nil
	}
	f, err := os.CreateTemp("", "auto-backup-mongo-*.yml")
	if err != nil {
		return "", fmt.Errorf("failed to create mongo config file: %w", err)
	}
	name := f.Name()

	var b strings.Builder
	if uri != "" {
		fmt.Fprintf(&b, "uri: %s\n", domain.EscapeOptionQuoted(uri))
	} else {
		fmt.Fprintf(&b, "password: %s\n", domain.EscapeOptionQuoted(pass))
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

func buildMongoConnURI(inst domain.MongoInstance) string {
	if inst.URI != "" {
		return inst.URI
	}
	host := inst.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := inst.Port
	if port == "" {
		port = "27017"
	}
	u := &url.URL{
		Scheme: "mongodb",
		Host:   net.JoinHostPort(host, port),
		Path:   "/",
	}
	if inst.User != "" || inst.Pass != "" {
		u.User = url.UserPassword(inst.User, inst.Pass)
		if inst.AuthDB != "" {
			q := u.Query()
			q.Set("authSource", inst.AuthDB)
			u.RawQuery = q.Encode()
		}
	}
	return u.String()
}

func WriteMongoListScriptFile(inst domain.MongoInstance) (string, error) {
	f, err := os.CreateTemp("", "auto-backup-mongo-list-*.js")
	if err != nil {
		return "", fmt.Errorf("failed to create mongo list script: %w", err)
	}
	name := f.Name()

	uriJSON, err := json.Marshal(buildMongoConnURI(inst))
	if err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}

	script := fmt.Sprintf(
		"const conn = new Mongo(%s);\n"+
			"const res = conn.getDB(\"admin\").adminCommand({ listDatabases: 1, nameOnly: true });\n"+
			"if (!res || !res.ok) { throw new Error(\"listDatabases failed\"); }\n"+
			"for (const d of (res.databases || [])) { if (d && d.name) { print(d.name); } }\n",
		string(uriJSON),
	)

	if _, err := f.WriteString(script); err != nil {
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

func listMongoDatabases(inst domain.MongoInstance) ([]string, error) {
	shellBin, ok := resolveCompanionBin(inst.DumpBin, "mongosh", "mongo")
	if !ok {
		return nil, fmt.Errorf("mongosh (or mongo) is required when using %s=* (install mongodb-mongosh, list database names as db1,db2, or leave %s empty to dump all databases into a single archive)", domain.InstanceKey("MONGO", inst.Index, "DATABASE"), domain.InstanceKey("MONGO", inst.Index, "DATABASE"))
	}

	scriptFile, err := WriteMongoListScriptFile(inst)
	if err != nil {
		return nil, err
	}
	defer os.Remove(scriptFile)

	cmd := exec.Command(shellBin, "--nodb", "--quiet", scriptFile)
	discovered, err := runQueryCommand(cmd, filepath.Base(shellBin))
	if err != nil {
		return nil, err
	}
	return filterDiscoveredDBs(discovered, inst.Databases, domain.IsMongoSystemDB), nil
}

func (d *MongoDumper) Dump(req domain.DumpRequest, log usecase.Logger) []usecase.DumpOutput {
	instances := domain.ResolveMongoInstances(req.Env)
	if len(instances) == 0 {
		instances = []domain.MongoInstance{domain.PrimaryMongoInstance(req.Env)}
	}

	if err := os.MkdirAll(req.BackupDir, 0o700); err != nil {
		return []usecase.DumpOutput{{
			Target: "mongo",
			Err:    fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err),
		}}
	}

	var outputs []usecase.DumpOutput
	usedNames := make(map[string]int)

	for _, inst := range instances {
		isSingleUnlabeled := len(instances) == 1 && inst.Index == 1 && inst.Tag == ""
		instTarget := domain.FormatTargetLabel("mongo", inst.Tag, "", isSingleUnlabeled)
		if err := domain.ValidateDumpBin("mongo", inst.DumpBin); err != nil {
			outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
			continue
		}

		cfgFile, err := WriteMongoConfigFile(inst.URI, inst.Pass)
		if err != nil {
			outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
			continue
		}

		// Empty MONGO_DATABASE without wildcard preserves the single full-instance archive behavior.
		if !inst.Wildcard && len(inst.Databases) == 0 {
			legacySingle := isSingleUnlabeled
			project, fileName := "", domain.BackupFileName(req.BaseName, "mongo", req.Timestamp, ".archive.gz")
			if !legacySingle {
				project = domain.ResolveProject(inst.Label, inst.Tag, "")
				fileName = domain.ProjectFileName(project, "mongo", "", req.Timestamp, ".archive.gz")
			}
			dumpFile := uniqueDumpPath(req.BackupDir, fileName, usedNames)
			log.Log("mongo", fmt.Sprintf("Starting backup of MongoDB (all databases, %s)", instTarget))

			args := domain.BuildMongoArgs(cfgFile, inst.URI, inst.Host, inst.Port, inst.User, inst.Pass, inst.AuthDB, "")
			cmd := exec.Command(inst.DumpBin, args...)
			if err := runDumpCommand(log, "mongo", "mongodump", cmd, dumpFile, false); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
			} else {
				outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Project: project, FilePath: dumpFile})
			}
			if cfgFile != "" {
				_ = os.Remove(cfgFile)
			}
			continue
		}

		dbs := inst.Databases
		if inst.Wildcard {
			log.Log("mongo", fmt.Sprintf("Discovering MongoDB databases for %s", instTarget))
			discovered, err := listMongoDatabases(inst)
			if err != nil {
				if cfgFile != "" {
					_ = os.Remove(cfgFile)
				}
				log.Log("mongo", fmt.Sprintf("ERROR: %s database discovery failed: %v", instTarget, err))
				outputs = append(outputs, usecase.DumpOutput{Target: instTarget, Err: err})
				continue
			}
			if len(discovered) == 0 {
				if cfgFile != "" {
					_ = os.Remove(cfgFile)
				}
				outputs = append(outputs, usecase.DumpOutput{
					Target: instTarget,
					Err:    fmt.Errorf("no user databases found on %s", instTarget),
				})
				continue
			}
			dbs = discovered
		}

		for _, db := range dbs {
			legacySingle := isSingleUnlabeled && !inst.Wildcard && len(dbs) == 1
			target := domain.FormatTargetLabel("mongo", inst.Tag, db, legacySingle)
			if err := domain.ValidateDatabaseName(db); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: target, Err: err})
				continue
			}
			project, fileName := "", domain.BackupFileName(req.BaseName, "mongo", req.Timestamp, ".archive.gz")
			if !legacySingle {
				project = domain.ResolveProject(inst.Label, inst.Tag, db)
				fileName = domain.ProjectFileName(project, "mongo", db, req.Timestamp, ".archive.gz")
			}
			dumpFile := uniqueDumpPath(req.BackupDir, fileName, usedNames)
			log.Log("mongo", fmt.Sprintf("Starting backup of MongoDB database '%s' (%s)", db, target))

			args := domain.BuildMongoArgs(cfgFile, inst.URI, inst.Host, inst.Port, inst.User, inst.Pass, inst.AuthDB, db)
			cmd := exec.Command(inst.DumpBin, args...)
			if err := runDumpCommand(log, "mongo", "mongodump", cmd, dumpFile, false); err != nil {
				outputs = append(outputs, usecase.DumpOutput{Target: target, Err: err})
				continue
			}
			outputs = append(outputs, usecase.DumpOutput{Target: target, Project: project, FilePath: dumpFile})
		}

		if cfgFile != "" {
			_ = os.Remove(cfgFile)
		}
	}

	return outputs
}
