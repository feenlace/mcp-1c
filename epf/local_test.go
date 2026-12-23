package epf

import (
	"testing"
	"time"
)

func TestLocalPairingCodeKeepsItsDeadline(t *testing.T) {
	b, address, stop, err := StartLocal()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if address.Port < 1 || !b.PairingStatus().Ready {
		t.Fatal("local listener was not ready")
	}
	code, deadline, err := b.PairingCode()
	if err != nil || len(code) != 64 || time.Until(deadline) <= 0 {
		t.Fatal("local code was not issued with a deadline")
	}
	issued := time.Now()
	repeated, sameDeadline, err := b.PairingCode()
	if err != nil || code != repeated || !deadline.Equal(sameDeadline) {
		t.Fatal("repeated issue replaced a current code")
	}
	b.mu.Lock()
	b.pairingExpires = time.Now().Add(-time.Second)
	b.mu.Unlock()
	// Both deadlines would be equal within one tick of a coarse clock.
	for !time.Now().After(issued) {
		time.Sleep(time.Millisecond)
	}
	replacement, newDeadline, err := b.PairingCode()
	if err != nil || replacement == code || !newDeadline.After(deadline) {
		t.Fatal("expired code was not replaced")
	}
	stop()
	if b.PairingStatus().Ready {
		t.Fatal("closed listener still reported ready")
	}
	if _, _, err := b.PairingCode(); err == nil {
		t.Fatal("closed listener issued a code")
	}
}
