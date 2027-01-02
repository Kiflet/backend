package app

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// TestAlertRulesMatchTheCode: Grafana's rules and dashboards name metrics
// the app has (one that doesn't exist never fires, and says nothing), and
// the rule on stale jobs names every job that runs each minute.
func TestAlertRulesMatchTheCode(t *testing.T) {
	const deployments = "../../deployments/grafana/"
	source, err := os.ReadFile("../../pkg/metrics/metrics.go")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, m := range regexp.MustCompile(`Name:\s+"(kiflet_[a-z_]+)"`).FindAllStringSubmatch(string(source), -1) {
		known[m[1]] = true
	}
	rulesFile := deployments + "provisioning/alerting/rules.yml"
	files, err := filepath.Glob(deployments + "dashboards/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no dashboards: %v", err)
	}
	for _, f := range append(files, rulesFile) {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range regexp.MustCompile(`kiflet_[a-z_]+`).FindAllString(string(raw), -1) {
			if !known[name] && !known[regexp.MustCompile(`_(bucket|sum|count)$`).ReplaceAllString(name, "")] {
				t.Errorf("%s reads %s, which pkg/metrics doesn't have", filepath.Base(f), name)
			}
		}
	}

	raw, err := os.ReadFile(rulesFile)
	if err != nil {
		t.Fatal(err)
	}
	var rules struct {
		Groups []struct {
			Rules []struct {
				UID  string `yaml:"uid"`
				Data []struct {
					Model struct {
						Expr string `yaml:"expr"`
					} `yaml:"model"`
				} `yaml:"data"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &rules); err != nil {
		t.Fatal(err)
	}
	seen, stale := map[string]bool{}, ""
	for _, g := range rules.Groups {
		for _, r := range g.Rules {
			if seen[r.UID] || r.UID == "" || len(r.Data) == 0 || r.Data[0].Model.Expr == "" {
				t.Errorf("rule %q: its UID is missing or taken, or it has no query", r.UID)
			}
			seen[r.UID] = true
			if r.UID == "kiflet-job-stale" {
				stale = r.Data[0].Model.Expr
			}
		}
	}
	names := regexp.MustCompile(`name=~"([^"]+)"`).FindStringSubmatch(stale)
	if names == nil {
		t.Fatalf("kiflet-job-stale names no jobs: %q", stale)
	}
	watched := regexp.MustCompile("^(" + names[1] + ")$")
	for _, j := range (upkeep{}).jobs() {
		if j.Every == time.Minute && !watched.MatchString(j.Name) {
			t.Errorf("no alert says that %s has stopped running", j.Name)
		}
	}
}
