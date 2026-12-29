package money

import "testing"

func TestParse(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "2875": 287500, " 2,875.5 ": 287550, "-100": -10000, "0.05": 5, "1,000,000.00": 100000000} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"12.345", "abc", "1e5", "--5", "5-", "NaN", "1.2.3"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) was taken", in)
		}
	}
	for santim, want := range map[int64]string{0: "", 287550: "2875.50", -10000: "-100.00", 5: "0.05", -5: "-0.05"} {
		if got := Text(santim); got != want {
			t.Errorf("Text(%d) = %q, want %q", santim, got, want)
		}
		if back, _ := Parse(Text(santim)); back != santim {
			t.Errorf("%d came back as %d", santim, back)
		}
	}
}
