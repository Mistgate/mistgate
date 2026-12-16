//go:build !js

package store

import "testing"

func TestAnnouncementStoreSQLite(t *testing.T) { announcementStoreProof(t, openTemp(t)) }
