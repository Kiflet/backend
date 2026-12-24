package service

import "testing"

// A number that can't be read is left out, and the proof is still good.
func TestPODPhoneIsReadOrLeftOut(t *testing.T) {
	for in, want := range map[string]string{" +251 911 234567 ": "0911234567", "0911 22": "", "ask Abebe": "", " ": "", "": ""} {
		p := PODInput{RecipientName: "Almaz", RecipientPhone: in}
		if err := p.Check(); err != nil {
			t.Errorf("phone %q: %v", in, err)
		}
		if p.RecipientPhone != want {
			t.Errorf("phone %q became %q, want %q", in, p.RecipientPhone, want)
		}
	}
}

func TestPODLocationReasonIsKnownOrOther(t *testing.T) {
	for in, want := range map[string]string{"met_elsewhere": "met_elsewhere", " gps_inaccurate ": "gps_inaccurate", "teleported": "other", "": ""} {
		p := PODInput{RecipientName: "Almaz", LocationReason: in}
		if err := p.Check(); err != nil {
			t.Fatal(err)
		}
		if p.LocationReason != want {
			t.Errorf("reason %q became %q, want %q", in, p.LocationReason, want)
		}
	}
}
