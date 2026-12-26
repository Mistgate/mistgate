package store

import "strconv"

// SettingDeviceIdleAfterDays is the subscription setting that controls when an unused device stops filling a place.
const SettingDeviceIdleAfterDays = "device_idle_after_days"

// DefaultDeviceIdleAfterDays is used for installations created before the setting was added.
const DefaultDeviceIdleAfterDays = 30

// deviceIdleDaysSQL is the stored setting, or its default.
var deviceIdleDaysSQL = `coalesce((SELECT CAST(v AS INTEGER) FROM setting WHERE k = '` + SettingDeviceIdleAfterDays + `'), ` +
	strconv.Itoa(DefaultDeviceIdleAfterDays) + `)`

// deviceIdleSQL is the one definition of device idleness used by limit counters and device rows. now is the
// placeholder of the current time (unix), never the time itself: a text that changes with the clock would fill the cache of
// prepared statements (maxCachedBatchStatements). The stored setting is read in the same query as the device snapshot.
func deviceIdleSQL(alias, now string) (idle, idleSince string) {
	days := deviceIdleDaysSQL
	// The newest evidence of use: the last fetch/sync/handshake (creation when there is none) or the last session a node saw.
	lastUse := `max(coalesce(nullif(` + alias + `.last_seen_at, 0), ` + alias + `.created_at), ` + alias + `.last_connected_at)`
	since := `(` + lastUse + ` + (` + days + `) * 86400)`
	idle = `((` + days + `) > 0 AND ` + since + ` <= ` + now + `)`
	idleSince = `CASE WHEN ` + idle + ` THEN ` + since + ` ELSE 0 END`
	return idle, idleSince
}
