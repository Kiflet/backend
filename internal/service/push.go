package service

import (
	"context"

	"github.com/kiflet/backend/internal/modules/notify"
)

// PushToken is what the driver app posts at sign-in, and whenever Expo
// gives the phone another token.
type PushToken struct {
	Token    string `json:"token"`
	Platform string `json:"platform"`
	DeviceID string `json:"device_id"`
}

// RegisterPush keeps where to notify the driver's phone, for as long as
// they are signed in on it.
func (s *SyncService) RegisterPush(ctx context.Context, p *Principal, t PushToken) error {
	if !p.IsDriver() {
		return ErrNotDriver
	}
	return s.pushes.Register(ctx, notify.Phone{
		TenantID: p.TenantID, DriverID: p.UserID, SessionID: p.SessionID,
		DeviceID: t.DeviceID, Platform: t.Platform, Token: t.Token,
	})
}
