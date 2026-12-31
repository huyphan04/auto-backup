package dumper

import (
	"archive/tar"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type NginxDumper struct{}

func NewNginx() *NginxDumper { return &NginxDumper{} }

func (d *NginxDumper) Name() string { return "nginx" }

func (d *NginxDumper) Dump(req domain.DumpRequest, log usecase.Logger) []usecase.DumpOutput {
	dst, err := d.dumpDir(req, log)
	if err != nil {
		return []usecase.DumpOutput{{Target: "nginx", Err: err}}
	}
	return []usecase.DumpOutput{{Target: "nginx", FilePath: dst}}
}

func (d *NginxDumper) dumpDir(req domain.DumpRequest, log usecase.Logger) (string, error) {
	configDir := req.Env.GetOrDefault("NGINX_CONFIG_DIR", "/etc/nginx")
	info, err := os.Stat(configDir)
	if err != nil {
		return "", fmt.Errorf("nginx config dir %s not accessible: %w", configDir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("nginx config path %s is not a directory", configDir)
	}

	if err := os.MkdirAll(req.BackupDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err)
	}

	excludes := domain.ParseNginxExcludes(req.Env.Get("NGINX_EXCLUDE"))
	dumpFile := filepath.Join(req.BackupDir, domain.BackupFileName(req.BaseName, "nginx", req.Timestamp, ".tar.gz"))
	log.Log("nginx", fmt.Sprintf("Starting backup of nginx config dir '%s'", configDir))

	var excludedSSL, excludedCustom int

	err = writeAtomic(dumpFile, true, func(w io.Writer) error {
		tw := tar.NewWriter(w)
		walkErr := filepath.WalkDir(configDir, func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				if p == configDir {
					return err
				}
				log.Log("nginx", fmt.Sprintf("WARNING: skipping unreadable path %s: %v", p, err))
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			relPath, err := filepath.Rel(configDir, p)
			if err != nil {
				return err
			}
			if relPath == "." {
				return nil
			}
			rel := filepath.ToSlash(relPath)

			if domain.IsSSLPath(rel) {
				excludedSSL++
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if domain.MatchesExtraExclude(rel, excludes) {
				excludedCustom++
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			linfo, err := os.Lstat(p)
			if err != nil {
				log.Log("nginx", fmt.Sprintf("WARNING: skipping unreadable path %s: %v", p, err))
				return nil
			}

			mode := linfo.Mode()
			switch {
			case mode&os.ModeSymlink != 0:
				target, err := os.Readlink(p)
				if err != nil {
					log.Log("nginx", fmt.Sprintf("WARNING: skipping unreadable symlink %s: %v", p, err))
					return nil
				}
				hdr, err := tar.FileInfoHeader(linfo, target)
				if err != nil {
					return err
				}
				hdr.Name = "nginx/" + rel
				return tw.WriteHeader(hdr)

			case mode.IsDir():
				hdr, err := tar.FileInfoHeader(linfo, "")
				if err != nil {
					return err
				}
				hdr.Name = "nginx/" + rel + "/"
				return tw.WriteHeader(hdr)

			case mode.IsRegular():
				// Open before writing the tar header so an unreadable file never corrupts the archive.
				f, err := os.Open(p)
				if err != nil {
					log.Log("nginx", fmt.Sprintf("WARNING: skipping unreadable file %s: %v", p, err))
					return nil
				}
				defer f.Close()

				hdr, err := tar.FileInfoHeader(linfo, "")
				if err != nil {
					return err
				}
				hdr.Name = "nginx/" + rel
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
				if _, err := io.Copy(tw, f); err != nil {
					return fmt.Errorf("failed reading %s: %w", p, err)
				}
				return nil

			default:
				return nil
			}
		})
		closeErr := tw.Close()
		if walkErr != nil {
			return walkErr
		}
		return closeErr
	})
	if err != nil {
		log.Log("nginx", fmt.Sprintf("ERROR: nginx backup failed: %v", err))
		return "", err
	}

	log.Log("nginx", fmt.Sprintf("excluded %d SSL entries", excludedSSL))
	if excludedCustom > 0 {
		log.Log("nginx", fmt.Sprintf("excluded %d custom entries via NGINX_EXCLUDE", excludedCustom))
	}
	logDumpCompleted(log, "nginx", dumpFile)
	return dumpFile, nil
}
