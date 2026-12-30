// Package sqlc_test checks the queries sqlc generates code from.
package sqlc_test

import (
	"strings"
	"testing"
)

// TestEveryQueryIsScopedByTenant (docs/audit-2026-11-19.md, D5): every query
// names tenant_id, or says on the line after its name why it doesn't:
//
//	-- name: GetSessionByToken :one
//	-- tenant: none, a session is found by its token before the company is known.
//
// so that a query that forgot the company can't pass for one that is
// global on purpose.
func TestEveryQueryIsScopedByTenant(t *testing.T) {
	queries := everyQuery(t)
	if len(queries) < 300 {
		t.Errorf("found only %d queries", len(queries))
	}
	for _, q := range queries {
		if why, ok := said(q.body, "tenant: none,"); ok {
			if len(why) < 10 {
				t.Errorf("%s: %s says it isn't scoped by tenant without saying why", q.file, q.name)
			}
			continue
		}
		if !strings.Contains(stripComments(q.body), "tenant_id") {
			t.Errorf("%s: %s doesn't name tenant_id: scope it, or say why not with \"-- tenant: none, <reason>\" on the line after its name", q.file, q.name)
		}
	}
}
