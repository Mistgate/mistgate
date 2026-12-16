//go:build js

package app

import (
	"github.com/mistgate/mistgate/internal/panel/health"
	"github.com/mistgate/mistgate/internal/panel/httpserver"
	"github.com/mistgate/mistgate/internal/panel/integrations"
)

// addIntegrationsWiring gives the status of the integrations its rows on the Cloudflare edition: the rows both editions have, and
// "unavailable in this edition" for the features the edition lacks (internal/panel/edition). The alerts are not raised here: the
// state of an isolate lives in memory and does not last.
func (k *core) addIntegrationsWiring(*health.Service) {
	k.newIntegrations()
	for id := range editionLacking {
		k.integ.Set(id, integrations.Unavailable)
	}
}

// addIntegrations mounts the IntegrationStatusService behind the session.
func (k *core) addIntegrations(cfg *httpserver.Config) {
	path, handler := k.integ.Handler()
	cfg.AdminHandlers = append(cfg.AdminHandlers, httpserver.AdminHandler{Path: path, Handler: handler})
}
