package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A token that may not see node addresses is refused on the protocols whose text cannot be cleaned before the handler runs,
// so nothing is changed by a call that is answered with an error.
func TestFilteredCallRefusedBeforeTheHandler(t *testing.T) {
	ctx := context.WithValue(context.Background(), principalKey{}, Principal{Token: true})
	for contentType, runs := range map[string]bool{
		"application/grpc": false, "application/grpc+proto": false, "Application/gRPC-Web+proto": false,
		"application/grpc-web-text": false, "application/connect+json": false,
		"application/json": true, "application/proto": true, "": true,
	} {
		ran := false
		r := httptest.NewRequest(http.MethodPost, "/x.Y/Z", nil)
		r.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		serveFiltered(ctx, w, r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			ran = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		}), "/x.Y/Z")
		if ran != runs || !runs && w.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%q: handler ran = %v, status %d", contentType, ran, w.Code)
		}
	}
}
