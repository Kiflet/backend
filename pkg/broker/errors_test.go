package broker

import (
	"errors"
	"testing"
)

func TestErrors(t *testing.T) {
	refused := errors.New("refused")
	if err := (Errors{nil, nil}).Err(); err != nil {
		t.Errorf("nothing failed: %v", err)
	}
	err := Errors{nil, refused, nil}.Err()
	if err == nil || !errors.Is(err, refused) || err.Error() != "1 of 3 messages failed, the first with: refused" {
		t.Errorf("one failed: %v", err)
	}
	if of(err, 0) != nil || !errors.Is(of(err, 1), refused) {
		t.Error("only the one that failed is to be tried again")
	}
	if of(err, 3) == nil {
		t.Error("a message the handler said nothing of counts as done")
	}
	if !errors.Is(of(refused, 2), refused) || of(nil, 2) != nil {
		t.Error("an error of the whole batch is each message's")
	}
}
