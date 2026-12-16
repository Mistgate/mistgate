//go:build !js

package app

import (
	"github.com/mistgate/mistgate/internal/panel/httpserver"
)

func (k *core) nodeCheckAdminHandlers() []httpserver.AdminHandler {
	path, handler := k.ncHandler()
	return []httpserver.AdminHandler{{Path: path, Handler: handler}}
}
