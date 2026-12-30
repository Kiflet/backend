package domain

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

func TestDeliveryOf(t *testing.T) {
	load, shown := loadThatIs(shipments.StatusDelivered), &proof.Delivery{ReceivedBy: "Hana"}
	load.CargoDescription, load.ActualDelivery = new("Coffee"), &now
	want := Delivery{
		TrackingNumber: load.TrackingNumber, Language: text.Amharic, Status: shipments.StatusDelivered,
		CompanyName: "Abay Freight", CompanyPhone: "0911223344",
		Origin: "Addis Ababa", Destination: "Adama", Cargo: "Coffee", DeliveredAt: &now, Proof: shown,
	}
	if got := DeliveryOf(load, abay, shown); !reflect.DeepEqual(*got, want) {
		t.Errorf("%+v\nwant %+v", *got, want)
	}
	load.CustomerConfirmedAt, load.CustomerFeedback = &now, new("Two bags torn")
	if got := DeliveryOf(load, abay, nil); got.ConfirmedAt == nil || got.Problem != "Two bags torn" {
		t.Errorf("once answered: %+v", got)
	}
}

func TestActions(t *testing.T) {
	for _, c := range []struct {
		d    Delivery
		want []Action
	}{
		{Delivery{Status: shipments.StatusDelivered}, []Action{Confirm, ReportProblem}},
		{Delivery{Status: shipments.StatusDelivered, Problem: "Two bags torn"}, []Action{Confirm, ReportProblem}},
		{Delivery{Status: shipments.StatusDelivered, ConfirmedAt: &now}, []Action{ReportProblem}},
		{Delivery{Status: shipments.StatusArrived}, nil},
	} {
		if got := c.d.Actions(); !slices.Equal(got, c.want) {
			t.Errorf("%s, confirmed %v: %v, want %v", c.d.Status, c.d.ConfirmedAt != nil, got, c.want)
		}
	}
}

func TestLinkWorks(t *testing.T) {
	load := loadThatIs(shipments.StatusDelivered)
	if !LinkWorks(load, now) {
		t.Error("the link of a load with no delivery yet doesn't work")
	}
	load.ActualDelivery = &now
	if last := now.Add(30 * 24 * time.Hour); !LinkWorks(load, last) || LinkWorks(load, last.Add(time.Second)) {
		t.Error("a link doesn't work for 30 days")
	}
}

func TestAnswer(t *testing.T) {
	for _, c := range []struct {
		said, want Answer
		err        error
	}{
		{Answer{Received: true}, Answer{Received: true}, nil},
		{Answer{Received: true, Note: " All well \n"}, Answer{Received: true, Note: "All well"}, nil},
		{Answer{Note: "  Two bags torn "}, Answer{Note: "Two bags torn"}, nil},
		{Answer{Note: "  "}, Answer{}, ErrNoteRequired},
		// Counted in letters, not in bytes.
		{Answer{Note: strings.Repeat("ሁ", 1001)}, Answer{Note: strings.Repeat("ሁ", 1000)}, nil},
	} {
		if got, err := c.said.Read(); got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%+v is read as %+v, %v; want %+v, %v", c.said, got, err, c.want, c.err)
		}
	}
}

func TestAlreadyIn(t *testing.T) {
	fresh, torn, confirmed := loadThatIs(shipments.StatusDelivered), loadThatIs(shipments.StatusDelivered), loadThatIs(shipments.StatusDelivered)
	torn.CustomerFeedback, confirmed.CustomerConfirmedAt = new("Two bags torn"), &now
	received, problem := Answer{Received: true, Note: "Thanks"}, Answer{Note: "Two bags torn"}
	for _, c := range []struct {
		answer Answer
		load   shipments.Shipment
		want   bool
	}{
		{received, fresh, false}, {received, torn, false}, {received, confirmed, true},
		{problem, fresh, false}, {problem, torn, true}, {problem, confirmed, false}, {Answer{Note: "Three"}, torn, false},
	} {
		if got := c.answer.AlreadyIn(c.load); got != c.want {
			t.Errorf("%+v is in a load with %v, %v: %v", c.answer, c.load.CustomerFeedback, c.load.CustomerConfirmedAt, got)
		}
	}
}
