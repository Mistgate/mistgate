// Package userapp is what sync tells the app about its notifications (spec 6a): the record of the device's "notify" switch and the
// events the person's notices have for the app. The texts are made by the people tick when a notice is final (telegram.
// RenderUserAppNotices); this runs in the public Worker and only reads and copies them, with no renderer or language table.
package userapp

import (
	"context"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Sync is what sync does for the notifications of one device. It records the device's switch (n.Notify, "on" or "off") only when it
// differs from what the device holds (dev is read with it). For a device that asked for events (n.Events) it returns the person's
// events and marks the new ones taken (store.TakeUserAppEvents). A failed switch write is the error; the events are then not read.
func Sync(ctx context.Context, st *store.Store, now time.Time, dev store.AccessDevice, n access.ClientNotify) ([]store.UserAppEvent, error) {
	if n.Notify != "" && n.Notify != dev.AppNotify {
		if err := st.SetDeviceAppNotify(ctx, dev.UserID, dev.ID, n.Notify, now); err != nil {
			return nil, err
		}
	}
	if !n.Events {
		return nil, nil
	}
	return st.TakeUserAppEvents(ctx, dev.UserID, dev.ID, now)
}
