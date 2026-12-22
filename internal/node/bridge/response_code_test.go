package bridge

import (
	"net/http"
	"strings"
	"testing"
)

func TestResponseCodeTakesOnlyShortCodes(t *testing.T) {
	for _, c := range []struct{ header, want string }{
		{"target_not_allowed", "target_not_allowed"}, {"pair_timeout", "pair_timeout"},
		{strings.Repeat("a", 65), "stream"}, {strings.Repeat("a", 5<<20), "stream"}, {"Not A Code", "stream"}, {"", "stream"},
	} {
		h := http.Header{}
		h.Set(ErrorHeader, c.header)
		if got := responseCode(http.StatusServiceUnavailable, h); got != c.want {
			t.Errorf("%.40q -> %q, want %q", c.header, got, c.want)
		}
	}
}
