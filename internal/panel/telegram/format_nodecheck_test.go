package telegram

import (
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// Each of the seven kinds of the node checks and the integrations status has a headline and a reason in English, Russian and
// Chinese, and the values of its params stand in the reason.
func TestNodeCheckAlertTexts(t *testing.T) {
	for _, tc := range []struct {
		a    store.HealthAlert
		want []string
	}{
		{store.HealthAlert{Kind: "ip_country_mismatch", NodeID: "de1", Subject: "v4", Params: map[string]string{"family": "4", "seen": "NL", "declared": "DE", "votes": "5", "answered": "6"}}, []string{"IPv4", "5", "6"}},
		{store.HealthAlert{Kind: "ip_country_mismatch", NodeID: "de1", Subject: "v6", Params: map[string]string{"family": "6", "seen": "NL", "declared": "DE", "votes": "3", "answered": "4"}}, []string{"IPv6", "3", "4"}},
		{store.HealthAlert{Kind: "ip_service_flag_lost", NodeID: "de1", Subject: "netflix/4", Params: map[string]string{"flag": "netflix", "family": "4"}}, []string{"Netflix", "IPv4"}},
		{store.HealthAlert{Kind: "ip_service_flag_lost", NodeID: "de1", Subject: "search_captcha/6", Params: map[string]string{"flag": "search_captcha", "family": "6"}}, []string{"IPv6"}},
		{store.HealthAlert{Kind: "backup_failed", Subject: "backup", Params: map[string]string{"error_code": "disk_full"}}, []string{"disk_full"}},
		{store.HealthAlert{Kind: "backup_failed", Subject: "backup", Params: map[string]string{"error_code": "backup_storage_failed"}}, nil},
		{store.HealthAlert{Kind: "admin_bot_down", Subject: "admin_bot", Params: map[string]string{"reason": "revoked"}}, nil},
		{store.HealthAlert{Kind: "admin_bot_down", Subject: "admin_bot", Params: map[string]string{"reason": "unreachable"}}, nil},
		{store.HealthAlert{Kind: "people_bot_down", Subject: "people_bot", Params: map[string]string{"reason": "conflict"}}, nil},
		{store.HealthAlert{Kind: "sub_host_down", Subject: "sub_host", Params: map[string]string{"reason": "bridge_down"}}, nil},
		{store.HealthAlert{Kind: "sub_host_down", Subject: "sub_host", Params: map[string]string{"reason": "caa_lost"}}, nil},
		{store.HealthAlert{Kind: "sub_host_down", Subject: "sub_host", Params: map[string]string{"reason": "cert"}}, nil},
		{store.HealthAlert{Kind: "reach_source_down", Subject: "ipinfo", Params: map[string]string{"source": "ipinfo", "reason": "parser_broken"}}, []string{"ipinfo"}},
	} {
		en, ru, zh := alertTitle("en", tc.a), alertTitle("ru", tc.a), alertTitle("zh", tc.a)
		if en == "" || en == strings.ReplaceAll(tc.a.Kind, "_", " ") || ru == en || zh == en || !hasHan(zh) {
			t.Errorf("%s: the titles %q / %q / %q are not three texts", tc.a.Kind, en, ru, zh)
		}
		enR, ruR, zhR := alertReason("en", tc.a), alertReason("ru", tc.a), alertReason("zh", tc.a)
		if enR == "" || ruR == enR || zhR == enR || !hasHan(zhR) {
			t.Errorf("%s %v: the reasons %q / %q / %q are not three texts", tc.a.Kind, tc.a.Params, enR, ruR, zhR)
		}
		for _, w := range tc.want {
			for _, r := range []string{enR, ruR, zhR} {
				if !strings.Contains(r, w) {
					t.Errorf("%s: reason %q lacks %q", tc.a.Kind, r, w)
				}
			}
		}
	}
}

// A backup that failed says why in words, not with the code of the backup service.
func TestBackupAlertSaysWhyInWords(t *testing.T) {
	for code := range backupReasons {
		a := store.HealthAlert{Kind: "backup_failed", Subject: "backup", Params: map[string]string{"error_code": code}}
		for _, l := range []L{"en", "ru", "zh"} {
			if r := alertReason(l, a); r == "" || strings.Contains(r, code) {
				t.Errorf("%s %s: %q", l, code, r)
			}
		}
	}
}
