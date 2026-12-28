package main

import (
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/config"
)

func TestRolesFlag(t *testing.T) {
	for _, tc := range []struct {
		name, args, want, refused string
	}{
		{name: "none: as ROLES says", want: "worker"},
		{name: "one word", args: "--roles=web,relay", want: "web,relay"},
		{name: "two words", args: "--roles web", want: "web"},
		{name: "no value", args: "--roles", refused: `unknown argument "--roles"`},
		{name: "another flag", args: "--port=1", refused: `unknown argument "--port=1"`},
		{name: "a role there isn't", args: "--roles=driver", refused: `"driver" isn't one of`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Roles: config.Roles{"worker": true}}
			err := rolesFlag(cfg, strings.Fields(tc.args))
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("error %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Roles.String(); got != tc.want {
				t.Errorf("roles %q, want %q", got, tc.want)
			}
		})
	}
}

// TestBackupArgs: what is kept, gone and expired are named together or not at
// all, since each says what the others mean.
func TestBackupArgs(t *testing.T) {
	const files = " --kept=k --gone=g --expired=e --keep-days=7"
	for _, tc := range []struct {
		name, args string
		want       backupArgs
		refused    bool
	}{
		{name: "a first backup", args: "--dir=d --time=t", want: backupArgs{dir: "d", time: "t"}},
		{
			name: "one after others", args: "--dir=d --time=t" + files,
			want: backupArgs{dir: "d", time: "t", kept: "k", gone: "g", expired: "e", keepDays: 7},
		},
		{name: "no folder", args: "--time=t" + files, refused: true},
		{name: "no time", args: "--dir=d", refused: true},
		{name: "one of the files left out", args: "--dir=d --time=t --kept=k --gone=g", refused: true},
		{name: "a word too many", args: "--dir=d --time=t more", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseBackupArgs(strings.Fields(tc.args))
			if tc.refused != (err != nil) {
				t.Fatalf("error %v, want it refused: %v", err, tc.refused)
			}
			if err == nil && got != tc.want {
				t.Errorf("%+v, want %+v", got, tc.want)
			}
		})
	}
}
