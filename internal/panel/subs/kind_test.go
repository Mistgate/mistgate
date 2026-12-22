package subs_test

import (
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/subclient"
)

// The kinds a node reads in its rules are the SubFormat numbers of the panel: a new format needs a kind.
func TestKindNumbersAreSubFormats(t *testing.T) {
	want := map[adminv1.SubFormat]subclient.Kind{
		adminv1.SubFormat_SUB_FORMAT_BASE64_URIS:  subclient.List,
		adminv1.SubFormat_SUB_FORMAT_USER_PAGE:    subclient.Page,
		adminv1.SubFormat_SUB_FORMAT_DECOY:        subclient.Decoy,
		adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML:  subclient.Mihomo,
		adminv1.SubFormat_SUB_FORMAT_XRAY_JSON:    subclient.XrayJSON,
		adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON: subclient.SingBox,
	}
	for n := range adminv1.SubFormat_name {
		f := adminv1.SubFormat(n)
		if k, ok := want[f]; f != adminv1.SubFormat_SUB_FORMAT_UNSPECIFIED && (!ok || int32(k) != n) {
			t.Errorf("%v = %d, its kind is %d", f, n, k)
		}
	}
}
