package store

import (
	"strings"
	"testing"
	"time"
)

func TestUserNotifySettingsValidation(t *testing.T) {
	for _, n := range []int{0, 1, 1440, 1441} {
		err := ValidUserDraftSettings(UserDraftSettings{TTL: time.Duration(n) * time.Minute})
		if (err == nil) != (n >= 1 && n <= 1440) {
			t.Errorf("ttl %d: %v", n, err)
		}
	}
	base := UserIncidentSettings{OpenAfter: time.Minute, Recover: 0, Cooldown: 0, Template: 1, Scope: "affected"}
	for _, field := range []struct {
		name     string
		min, max int
		set      func(*UserIncidentSettings, int)
	}{
		{"open", 1, 240, func(v *UserIncidentSettings, n int) { v.OpenAfter = time.Duration(n) * time.Minute }},
		{"recover", 0, 60, func(v *UserIncidentSettings, n int) { v.Recover = time.Duration(n) * time.Minute }},
		{"cooldown", 0, 1440, func(v *UserIncidentSettings, n int) { v.Cooldown = time.Duration(n) * time.Minute }},
		{"template", 1, 3, func(v *UserIncidentSettings, n int) { v.Template = n }},
	} {
		for _, n := range []int{field.min - 1, field.min, field.max, field.max + 1} {
			v := base
			field.set(&v, n)
			err := ValidUserIncidentSettings(v)
			if (err == nil) != (n >= field.min && n <= field.max) {
				t.Errorf("%s %d: %v", field.name, n, err)
			}
		}
	}
	for _, scope := range []string{"affected", "group", "all", "", "other"} {
		v := base
		v.Scope = scope
		if (ValidUserIncidentSettings(v) == nil) != (scope == "affected" || scope == "group" || scope == "all") {
			t.Errorf("scope %q", scope)
		}
	}
	for _, own := range []string{"hello", strings.Repeat("a", 300), strings.Repeat("a", 301), "HTTPS://example.com", "www.example.com", "t.me/example", "tg://example"} {
		v := base
		v.Own = own
		valid := own == "hello" || len(own) == 300
		if (ValidUserIncidentSettings(v) == nil) != valid {
			t.Errorf("own %q", own)
		}
	}
}
