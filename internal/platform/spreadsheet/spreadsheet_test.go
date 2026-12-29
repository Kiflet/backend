package spreadsheet

import (
	"errors"
	"strings"
	"testing"
)

func TestWriter(t *testing.T) {
	var file strings.Builder
	w, err := New(&file, "Customer", "Weight (kg)")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.Row(Text("አበበ, እና ልጆቹ"), Number(1250.5)), w.Row(Text("=1+1"), Number(0)), w.Close()); err != nil {
		t.Fatal(err)
	}
	if want := "\xEF\xBB\xBFCustomer,Weight (kg)\n\"አበበ, እና ልጆቹ\",1250.5\n'=1+1,\n"; file.String() != want {
		t.Errorf("wrote %q, want %q", file.String(), want)
	}
}

// full takes so many writes, and then no more.
type full struct{ takes int }

var errFull = errors.New("no one is reading")

func (f *full) Write(p []byte) (int, error) {
	if f.takes--; f.takes < 0 {
		return 0, errFull
	}
	return len(p), nil
}

func TestWriterFails(t *testing.T) {
	if _, err := New(&full{}); !errors.Is(err, errFull) {
		t.Errorf("before the first byte: %v", err)
	}
	w, err := New(&full{takes: 1}, "Customer")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); !errors.Is(err, errFull) {
		t.Errorf("at its end: %v", err)
	}
}

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		`=HYPERLINK("x")`: `'=HYPERLINK("x")`, "+251911": "'+251911", "-1": "'-1", "@SUM(A1)": "'@SUM(A1)", "\t=1": "'\t=1", "\r=1": "'\r=1",
		"Abebe Kebede": "Abebe Kebede", "አበበ": "አበበ", "": "",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}
