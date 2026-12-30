package domain

import (
	"strings"
	"testing"
	"time"
)

// TestParts: a text counts as the SMS the provider charges for.
func TestParts(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		want int32
	}{
		"nothing":                       {"", 1},
		"one full SMS":                  {strings.Repeat("a", 160), 1},
		"one letter more":               {strings.Repeat("a", 161), 2},
		"two full parts":                {strings.Repeat("a", 306), 2},
		"one letter more than two":      {strings.Repeat("a", 307), 3},
		"one full SMS in Amharic":       {strings.Repeat("ሀ", 70), 1},
		"one letter more in Amharic":    {strings.Repeat("ሀ", 71), 2},
		"Amharic among English letters": {"Kiflet: ጭነትዎ ተልኳል " + strings.Repeat("x", 60), 2},
		"two lines":                     {"line one\nline two", 1},
		"a tab isn't in the alphabet":   {"\t" + strings.Repeat("a", 70), 2},
	} {
		if got := Parts(tt.body); got != tt.want {
			t.Errorf("%s: %d parts, want %d", name, got, tt.want)
		}
	}
}

func TestAllowance(t *testing.T) {
	paying := Allowance{PerHour: 1000}
	trial := Allowance{PerHour: 100, Trial: 500}
	for name, tt := range map[string]struct {
		got  *Refusal
		want string
	}{
		"the hour's last text":           {paying.Hour(999, 1), ""},
		"a text over the hour's":         {paying.Hour(999, 2), "the limit of 1000 text messages an hour was reached"},
		"a trial's hour is shorter":      {trial.Hour(100, 1), "the limit of 100 text messages an hour was reached"},
		"the trial's last text":          {trial.WholeTrial(499, 1), ""},
		"a text over the trial's":        {trial.WholeTrial(500, 1), "the free trial's 500 text messages are used up"},
		"a company that pays has no end": {paying.WholeTrial(1_000_000, 5), ""},
	} {
		switch {
		case tt.want == "" && tt.got != nil:
			t.Errorf("%s: refused, %q", name, tt.got.Reason)
		case tt.want != "" && (tt.got == nil || tt.got.Reason != tt.want || tt.got.Alert == ""):
			t.Errorf("%s: %+v, want %q", name, tt.got, tt.want)
		}
	}
}

func TestRetries(t *testing.T) {
	const never = time.Duration(-1)
	for name, tt := range map[string]struct {
		after func(int32) (time.Duration, bool)
		want  []time.Duration // after one try, two…
	}{
		"a text":   {TextRetry, []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, never}},
		"an email": {EmailRetry, []time.Duration{time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour, never}},
	} {
		for i, want := range tt.want {
			got, again := tt.after(int32(i + 1))
			if again != (want != never) || again && got != want {
				t.Errorf("%s after %d tries: %v, %v; want %v", name, i+1, got, again, want)
			}
		}
	}
	if _, again := TextRetry(0); again {
		t.Error("a text that wasn't tried is tried again")
	}
}

func TestDelivery(t *testing.T) {
	for word, want := range map[string]Delivery{
		"delivered": Delivered, " DELIVRD ": Delivered,
		"undelivered": Undelivered, "UNDELIV": Undelivered, "failed": Undelivered, "Rejected": Undelivered,
		"rejectd": Undelivered, "expired": Undelivered,
		"queued": "", "sent": "", "": "",
	} {
		if got, final := ParseDelivery(word); got != want || final != (want != "") {
			t.Errorf("%q: %q, %v; want %q", word, got, final, want)
		}
	}
	for _, tt := range []struct {
		status string
		said   *string
		want   State
	}{
		{"queued", nil, "queued"},
		{"sent", nil, "sent"},
		{"sent", new("delivered"), "delivered"},
		{"sent", new("undelivered"), "undelivered"},
		{"failed", new("undelivered"), "failed"},
	} {
		if got := StateOf(tt.status, tt.said); got != tt.want {
			t.Errorf("%s, %v: %q, want %q", tt.status, tt.said, got, tt.want)
		}
	}
}

func TestLetter(t *testing.T) {
	got := Letter("Kiflet", " Abebe Bikila ", []string{"Your invoice is ready.", "Pay it by Friday."})
	if want := "Hello Abebe,\n\nYour invoice is ready.\n\nPay it by Friday.\n\n— Kiflet\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := Letter("Kiflet", " ", nil), "Hello,\n\n— Kiflet\n"; got != want {
		t.Errorf("to no one by name: %q, want %q", got, want)
	}
}

func TestReason(t *testing.T) {
	page := "ስህተት"
	for in, want := range map[string]string{
		"down": "down", page[:4]: page[:3], "n\x00o\x00": "no", strings.Repeat("ሀ", 301): strings.Repeat("ሀ", 300),
	} {
		if got := Reason(in); got != want {
			t.Errorf("Reason(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	for in, want := range map[string]string{"": "", "abc": "abc", "abcd": "abc", "ሀሁ": "ሀሁ", "ሀሁሂሃ": "ሀሁሂ"} {
		if got := Cut(in, 3); got != want {
			t.Errorf("Cut(%q, 3) = %q, want %q", in, got, want)
		}
	}
}
