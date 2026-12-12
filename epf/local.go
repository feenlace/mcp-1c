package epf

import (
	"context"
	"errors"
	"net"
	"time"
)

// StartLocal opens the native connector listener without a code file or web origin.
func StartLocal() (*Bridge, *net.TCPAddr, func(), error) {
	return StartLocalWithWaitLimit(0)
}

// StartLocalWithWaitLimit configures the optional negotiated wait cap before listening.
func StartLocalWithWaitLimit(limit time.Duration) (*Bridge, *net.TCPAddr, func(), error) {
	b, err := New(randomToken(32), nil)
	if err != nil {
		return nil, nil, nil, err
	}
	b.endpoint = "epf://local"
	b.pairing, b.pairingExpires = "", time.Time{}
	b.SetDefaultWaitLimit(limit)
	addr, stop, err := b.start("127.0.0.1:0")
	if err != nil {
		return nil, nil, nil, err
	}
	return b, addr, stop, nil
}

type PairingStatus struct {
	Ready, Paired bool
	Generation    uint64
	ExpiresAt     time.Time
}

// PairingStatus contains no credentials.
func (b *Bridge) PairingStatus() PairingStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.started || b.closed {
		return PairingStatus{}
	}
	v := PairingStatus{Ready: true, Paired: b.session != "", Generation: b.pairingGeneration}
	if b.pairing != "" && time.Now().Before(b.pairingExpires) {
		v.ExpiresAt = b.pairingExpires
	}
	return v
}

// PairingCode is for the local editor after authorization, never the file issuer.
func (b *Bridge) PairingCode() (string, time.Time, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.started || b.closed || b.codeFile != nil || b.webOrigin != "" {
		return "", time.Time{}, errors.New("EPF недоступен. Повторите запуск в настройках")
	}
	if b.session != "" {
		return "", time.Time{}, errors.New("Обработка уже сопряжена. Остановите её в 1С, чтобы получить новый код")
	}
	if b.pairing == "" || !time.Now().Before(b.pairingExpires) {
		if err := b.issueCode(); err != nil {
			return "", time.Time{}, err
		}
	}
	return b.pairing, b.pairingExpires, nil
}

// PinnedGeneration identifies a pairing without retaining its request context or token.
func (b *Bridge) PinnedGeneration(ctx context.Context) uint64 {
	if pin, ok := ctx.Value(sessionPinKey{}).(sessionPin); ok && pin.bridge == b {
		return pin.generation
	}
	return 0
}
