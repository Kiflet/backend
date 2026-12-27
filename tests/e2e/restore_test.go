//go:build e2e

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestBackupAndRestore (operations) is the restore drill: scripts/backup.sh,
// fetch-backup.sh and restore.sh, run on staging as on a production machine
// with staging's backup.env. The backup is encrypted with a key the test
// makes and copied to a bucket (a second one in staging's Garage). Then the
// copies on the machine are lost, as with the machine, and the backup comes
// back from the bucket. A company that signed up before the backup is back
// after the restore, still signed in, and one that signed up after it is
// gone. The app's bucket has the files it had, and a second backup copies none
// of them again.
//
// It replaces staging's data, so it is in the last file: Go runs a
// package's tests in the order of their files.
func TestBackupAndRestore(t *testing.T) {
	for _, tool := range []string{"age", "age-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s: backups are encrypted with age; install it (apt install age, dnf install age or brew install age)", err)
		}
	}
	key, recipient := ageKey(t)
	env := []string{"BACKUP_ENV_FILE=" + setting("E2E_BACKUP_ENV_FILE", "deployments/staging/backup.env")}

	if out, err := run(t, "backup.sh", append(env, "BACKUP_DIR="+t.TempDir())); err == nil || !strings.Contains(out, "only encrypted") {
		t.Fatalf("backup.sh with a bucket and no key: %v, want it to refuse", err)
	}

	before := signUp(t, "Before The Backup Freight")
	env = append(env, "BACKUP_AGE_RECIPIENTS="+recipient)
	out := script(t, "backup.sh", append(env, "BACKUP_DIR="+t.TempDir()))
	made := backupFiles(t, out)
	if !strings.Contains(out, "\nOff-site: kiflet-backups\n") {
		t.Error("backup.sh copied nothing off the machine")
	}
	for _, f := range made {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if info, _ := os.Stat(f); info.Mode().Perm() != 0o600 {
			t.Errorf("backup %s: mode %v, want a file only its owner can read", f, info.Mode().Perm())
		}
		if !strings.HasSuffix(f, ".age") || !bytes.HasPrefix(raw, []byte("age-encryption.org/v1\n")) {
			t.Errorf("backup %s isn't encrypted with age", f)
		}
	}
	if names := archived(t, decrypt(t, key, made["Files"])); !names["./keys/app_secret"] {
		t.Errorf("the files backup holds %v, without the app secret", names)
	}
	// The delivery test stored a signature and a photo in the bucket.
	had := appFiles(t)
	if len(had) == 0 {
		t.Fatal("the app's bucket has no files to back up")
	}
	stored := listed(t, decrypt(t, key, made["Objects"]))
	if len(stored) != len(had) {
		t.Errorf("the backup lists %d files, and the app's bucket has %d", len(stored), len(had))
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(made["Objects"]), "objects", "*", "*")); len(left) > 0 {
		t.Errorf("%d files stayed on the machine after they were copied off it", len(left))
	}
	if out := script(t, "backup.sh", append(env, "BACKUP_DIR="+t.TempDir())); !strings.Contains(out, fmt.Sprintf("\n%d files, 0 of them new ", len(had))) {
		t.Errorf("a second backup doesn't say that none of the %d files is new", len(had))
	}
	envFile := setting("E2E_ENV_FILE", "deployments/staging/staging.env")
	if names := archived(t, decrypt(t, key, made["Settings"])); !names[envFile] || !names["deployments/staging/backup.env"] {
		t.Errorf("the settings backup holds %v, without %s and backup.env", names, envFile)
	}

	// The machine is lost: the backup comes from the bucket, the same bytes.
	after := signUp(t, "After The Backup Freight")
	stamp := regexp.MustCompile(`\d{8}_\d{6}`).FindString(filepath.Base(made["Database"]))
	fetched := backupFiles(t, script(t, "fetch-backup.sh", append(env, "BACKUP_DIR="+t.TempDir()), stamp))
	for what, f := range fetched {
		got, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if want, _ := os.ReadFile(made[what]); filepath.Base(f) != filepath.Base(made[what]) || !bytes.Equal(got, want) {
			t.Fatalf("fetch-backup.sh brought %s back as %s, not as it was made", made[what], f)
		}
	}

	for _, name := range stored {
		f := filepath.Join(filepath.Dir(fetched["Objects"]), "objects", name)
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(f, ".age") || !bytes.HasPrefix(raw, []byte("age-encryption.org/v1\n")) {
			t.Errorf("%s was off the machine and isn't encrypted with age", f)
		}
	}
	// One file is lost, and one is new since the backup.
	lost := slices.Sorted(maps.Keys(had))[0]
	appBucket(t, "deletefile", "offsite:kiflet/"+lost)
	appBucket(t, "copyto", "offsite:kiflet/"+slices.Sorted(maps.Keys(had))[1], "offsite:kiflet/since/the-backup.jpg")
	changed := appFiles(t)

	// With another key nothing changes, the app included.
	other, _ := ageKey(t)
	if out, err := run(t, "restore.sh", []string{"CONFIRM=yes", "AGE_IDENTITY=" + other}, fetched["Database"], fetched["Files"], fetched["Objects"]); err == nil || !strings.Contains(out, "Nothing changed") {
		t.Fatalf("restore.sh with the wrong key: %v, want it to refuse", err)
	}
	if p := after.get("/app"); p.Status != http.StatusOK {
		t.Fatalf("after restore.sh refused, the app answers %d", p.Status)
	}
	if now := appFiles(t); !maps.Equal(now, changed) {
		t.Fatalf("restore.sh refused, and the app's bucket went from %v to %v", changed, now)
	}

	script(t, "restore.sh", []string{"CONFIRM=yes", "AGE_IDENTITY=" + key}, fetched["Database"], fetched["Files"], fetched["Objects"])
	if now := appFiles(t); !maps.Equal(now, had) {
		t.Errorf("after the restore the app's bucket has %v, want what it had, %v", now, had)
	}
	within(t, 2*time.Minute, "the app to be ready again", func() bool {
		res, err := newClient(nil).Get(appURL + "/readyz")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})

	// The session from before the backup still holds: the same database, and
	// the same secret. With two instances, one can answer /readyz while the
	// other is still starting, and Caddy answers 502 for that one: such an
	// answer is asked again, any other is the result.
	var p page
	within(t, time.Minute, "the company from before the backup", func() bool {
		p = before.get("/app")
		return p.Status != http.StatusBadGateway
	})
	if p.Status != http.StatusOK || !strings.Contains(p.Body, before.company) {
		t.Errorf("the company from before the backup: status %d", p.Status)
	}
	within(t, time.Minute, "the company from after the backup signing in", func() bool {
		p = newBrowser(t).post("/login", url.Values{"identifier": {after.email}, "password": {password}})
		return p.Status != http.StatusBadGateway
	})
	if p.Status != http.StatusUnauthorized {
		t.Errorf("the company from after the backup signing in: status %d, want it unknown", p.Status)
	}
}

// TestPointInTimeRestore (operations) is the drill for WAL archiving
// (staging has WAL_ARCHIVE=on): a base backup, WAL shipped encrypted to the
// bucket, the machine lost, and the database brought back from the bucket to
// a moment between two sign-ups. The company from before that moment is
// back, and the one from after it is gone.
//
// It replaces staging's data, after TestBackupAndRestore.
func TestPointInTimeRestore(t *testing.T) {
	key, recipient := ageKey(t)
	dir := t.TempDir()
	env := []string{
		"BACKUP_ENV_FILE=" + setting("E2E_BACKUP_ENV_FILE", "deployments/staging/backup.env"),
		"BACKUP_AGE_RECIPIENTS=" + recipient, "BACKUP_DIR=" + dir,
	}

	out := script(t, "backup.sh", env)
	m := regexp.MustCompile(`(?m)^Base: +(\S+kiflet_(\d{8}_\d{6})_base\.tar\.gz\.age)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal("backup.sh made no base backup, with WAL archiving on")
	}
	stamp := m[2]

	kept := signUp(t, "Before The Mistake Freight")
	time.Sleep(2 * time.Second)
	moment := time.Now().UTC().Format("2006-01-02 15:04:05.000") + "+00"
	time.Sleep(2 * time.Second)
	lost := signUp(t, "After The Mistake Freight")

	// The segment holding both sign-ups is closed, archived and shipped.
	compose(t, "exec", "-T", "postgres", "psql", "-U", "logistics", "-d", "postgres", "-qtAc", "SELECT pg_switch_wal()")
	shipped := regexp.MustCompile(`Shipped ([1-9]\d*) WAL file\(s\) to kiflet-backups/wal\.`)
	within(t, time.Minute, "WAL to be shipped", func() bool {
		return shipped.MatchString(script(t, "ship-wal.sh", env))
	})

	// The machine is lost: the base backup and the WAL come from the bucket.
	fresh := t.TempDir()
	fetched := script(t, "fetch-backup.sh", []string{env[0], "BACKUP_DIR=" + fresh}, stamp)
	base := filepath.Join(fresh, "kiflet_"+stamp+"_base.tar.gz.age")
	if !strings.Contains(fetched, "\nBase:     "+base+"\n") {
		t.Fatalf("fetch-backup.sh didn't fetch the base backup %s", base)
	}
	if wal, _ := filepath.Glob(filepath.Join(fresh, "wal", "*.gz.age")); len(wal) == 0 {
		t.Fatal("fetch-backup.sh fetched no WAL")
	}

	script(t, "restore-pitr.sh", []string{"CONFIRM=yes", "AGE_IDENTITY=" + key, "BACKUP_DIR=" + fresh}, base, moment)
	within(t, 2*time.Minute, "the app to be ready again", func() bool {
		res, err := newClient(nil).Get(appURL + "/readyz")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})

	if p := kept.get("/app"); p.Status != http.StatusOK || !strings.Contains(p.Body, kept.company) {
		t.Errorf("the company from before the moment: status %d", p.Status)
	}
	// Signing in writes a session: the database takes changes again.
	if p := newBrowser(t).post("/login", url.Values{"identifier": {kept.email}, "password": {password}}); p.Status >= 400 {
		t.Errorf("the company from before the moment signing in: status %d", p.Status)
	}
	if p := newBrowser(t).post("/login", url.Values{"identifier": {lost.email}, "password": {password}}); p.Status != http.StatusUnauthorized {
		t.Errorf("the company from after the moment signing in: status %d, want it unknown", p.Status)
	}
}

// appBucket runs rclone on the app's own bucket, which it calls offsite: in
// the backups' container, with the app's key.
func appBucket(t *testing.T, args ...string) string {
	t.Helper()
	env, err := os.ReadFile(filepath.Join("..", "..", setting("E2E_ENV_FILE", "deployments/staging/staging.env")))
	if err != nil {
		t.Fatal(err)
	}
	app := func(name string) string {
		m := regexp.MustCompile(`(?m)^` + name + `=(\S+)$`).FindSubmatch(env)
		if m == nil {
			t.Fatalf("staging's settings have no %s", name)
		}
		return string(m[1])
	}
	cmd := exec.Command("docker", append([]string{"compose", "--progress", "quiet", "--env-file", "/dev/null",
		"run", "--rm", "--no-deps", "-T", "offsite"}, args...)...)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "COMPOSE_FILE=deployments/docker-compose.backup.yml:deployments/staging/backup.yml",
		"BACKUP_S3_ENDPOINT="+app("S3_ENDPOINT"), "BACKUP_S3_REGION="+app("S3_REGION"),
		"BACKUP_S3_ACCESS_KEY="+app("S3_ACCESS_KEY"), "BACKUP_S3_SECRET_KEY="+app("S3_SECRET_KEY"))
	var said bytes.Buffer
	cmd.Stderr = &said
	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("rclone %v: %v\n%s", args, err, said.String())
	}
	return string(b)
}

// appFiles are the files in the app's bucket, and their MD5s.
func appFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for line := range strings.Lines(appBucket(t, "md5sum", "offsite:kiflet")) {
		sum, name, ok := strings.Cut(strings.TrimSpace(line), "  ")
		if !ok {
			t.Fatalf("rclone md5sum printed %q", line)
		}
		files[name] = sum
	}
	return files
}

// listed reads a backup's list of the app's files: their keys, and what holds
// each under objects/.
func listed(t *testing.T, file string) map[string]string {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // only read
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for dec := json.NewDecoder(z); ; {
		var e struct{ Key, File string }
		if err := dec.Decode(&e); err == io.EOF {
			return files
		} else if err != nil {
			t.Fatal(err)
		}
		files[e.Key] = e.File
	}
}

// compose runs docker compose on staging's stack.
func compose(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", append([]string{"compose", "--env-file", setting("E2E_ENV_FILE", "deployments/staging/staging.env")}, args...)...)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "COMPOSE_FILE="+setting("E2E_COMPOSE_FILE", "deployments/docker-compose.prod.yml:deployments/staging/compose.yml"))
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker compose %v: %v\n%s", args, err, b)
	}
	return string(b)
}

var backupFileRe = regexp.MustCompile(`(?m)^(Database|Files|Settings|Objects): +(\S+)$`)

// backupFiles reads the files a script named: Database, Files and Settings.
func backupFiles(t *testing.T, out string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, m := range backupFileRe.FindAllStringSubmatch(out, -1) {
		files[m[1]] = m[2]
	}
	// Staging keeps its files in Garage, so the bucket is backed up too.
	if len(files) != 4 {
		t.Fatalf("the script named %v, want the database, files, settings and objects", files)
	}
	return files
}

// ageKey makes an age key pair: the private key's file, and the public key.
func ageKey(t *testing.T) (file, recipient string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "backup.key")
	if b, err := exec.Command("age-keygen", "-o", file).CombinedOutput(); err != nil {
		t.Fatalf("age-keygen: %v\n%s", err, b)
	}
	b, err := exec.Command("age-keygen", "-y", file).Output()
	if err != nil {
		t.Fatalf("age-keygen -y: %v", err)
	}
	return file, strings.TrimSpace(string(b))
}

// decrypt decrypts a backup with the key in a file, into a file of its own.
func decrypt(t *testing.T, key, file string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), strings.TrimSuffix(filepath.Base(file), ".age"))
	if b, err := exec.Command("age", "-d", "-i", key, "-o", out, file).CombinedOutput(); err != nil {
		t.Fatalf("decrypting %s: %v\n%s", file, err, b)
	}
	return out
}

// script runs one of scripts/ on staging's stack, with extra variables in
// its environment, and returns what it printed.
func script(t *testing.T, name string, env []string, args ...string) string {
	t.Helper()
	out, err := run(t, name, env, args...)
	if err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
	return out
}

// run is script for a script that may fail.
func run(t *testing.T, name string, env []string, args ...string) (string, error) {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "scripts", name))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(),
		"COMPOSE_FILE="+setting("E2E_COMPOSE_FILE", "deployments/docker-compose.prod.yml:deployments/staging/compose.yml"),
		"ENV_FILE="+setting("E2E_ENV_FILE", "deployments/staging/staging.env"),
	)
	cmd.Env = append(cmd.Env, env...)
	b, err := cmd.CombinedOutput()
	t.Logf("%s:\n%s", name, b)
	return string(b), err
}

// archived lists the names in a .tar.gz.
func archived(t *testing.T, file string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	r := tar.NewReader(z)
	for {
		h, err := r.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names[h.Name] = true
	}
}
