package database

import "testing"

func TestCopies(t *testing.T) {
	for url, want := range map[string]int{
		"postgres://logistics@10.0.0.5:5432/logistics?sslmode=disable":                                              0,
		"postgres://logistics@10.0.0.5:5432,10.0.0.6:5432/logistics?sslmode=disable":                                1,
		"postgres://logistics@10.0.0.5:5432,10.0.0.6:5432/logistics?sslmode=prefer&target_session_attrs=read-write": 1,
	} {
		d, err := NewDirect(url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Copies(); got != want {
			t.Errorf("%s: %d copies, want %d", url, got, want)
		}
	}
}
