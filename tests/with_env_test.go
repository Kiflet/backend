package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scripts/with-env.sh, which make run and its like go through: .env gives what nobody
// set, and wins over the Makefile's defaults alone.
func TestWithEnv(t *testing.T) {
	script, err := filepath.Abs("../scripts/with-env.sh")
	if err != nil {
		t.Fatal(err)
	}
	const settings = `
# A comment.
PORT=${PORT:-8080}
PUBLIC_URL="http://localhost:${PORT}"
DATABASE_URL="postgres://localhost:5434/mine?sslmode=disable&a=b"
SUPPORT_HOURS="Mon to Sat, 08:00 to 18:00"
`
	for _, c := range []struct {
		name string
		file string
		set  []string
		want []string // of PORT, PUBLIC_URL, DATABASE_URL, RABBITMQ_URL, SUPPORT_HOURS
	}{
		{"what .env says", settings, nil, []string{
			"8080", "http://localhost:8080", "postgres://localhost:5434/mine?sslmode=disable&a=b", "unset",
			"Mon to Sat, 08:00 to 18:00"}},
		{"what was given wins", settings, []string{"PORT=8090", "DATABASE_URL=postgres://given", "SUPPORT_HOURS="}, []string{
			"8090", "http://localhost:8090", "postgres://given", "unset", ""}},
		{"the Makefile's defaults don't", settings,
			[]string{"DATABASE_URL=postgres://default", "RABBITMQ_URL=amqp://default", "DEFAULTED=DATABASE_URL RABBITMQ_URL"},
			[]string{"8080", "http://localhost:8080", "postgres://localhost:5434/mine?sslmode=disable&a=b", "amqp://default",
				"Mon to Sat, 08:00 to 18:00"}},
		{"no .env", "", []string{"DATABASE_URL=it's a default", "DEFAULTED=DATABASE_URL"},
			[]string{"unset", "unset", "it's a default", "unset", "unset"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := command(t, script, c.file, c.set)
			out, err := cmd.CombinedOutput()
			if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); err != nil ||
				strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Errorf("got %q (%v), want %q", got, err, c.want)
			}
		})
	}
}

// A value with spaces and no quotes stops the command, and says where it is.
func TestWithEnvStopsAtAMistake(t *testing.T) {
	script, err := filepath.Abs("../scripts/with-env.sh")
	if err != nil {
		t.Fatal(err)
	}
	out, err := command(t, script, "PORT=8080\nSUPPORT_HOURS=Mon to Sat\n", nil).CombinedOutput()
	if err == nil || !strings.Contains(string(out), ".env") || strings.Contains(string(out), "8080") {
		t.Errorf("went on (%v): %s", err, out)
	}
}

// command prints what it was given of each setting, run by script in a folder with file
// as its .env, with only set in its environment.
func command(t *testing.T, script, file string, set []string) *exec.Cmd {
	t.Helper()
	dir := t.TempDir()
	if file != "" {
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(script, "sh", "-c",
		`for name in PORT PUBLIC_URL DATABASE_URL RABBITMQ_URL SUPPORT_HOURS; do eval "echo \"\${$name-unset}\""; done`)
	cmd.Dir, cmd.Env = dir, append([]string{"PATH=" + os.Getenv("PATH")}, set...)
	return cmd
}
