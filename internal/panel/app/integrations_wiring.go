//go:build !js

package app

import "github.com/mistgate/mistgate/internal/panel/health"

func (k *core) addIntegrationsWiring(hl *health.Service) {}
