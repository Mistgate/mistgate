//go:build !js

package app

import (
	"github.com/mistgate/mistgate/internal/panel/httpserver"
	"github.com/mistgate/mistgate/internal/panel/nodecheck"
)

func (k *core) nodeCheckAdminHandlers() []httpserver.AdminHandler {
	path, handler := nodecheck.New(k.st, k.fl, k.log, k.c.Clock).Handler()
	return []httpserver.AdminHandler{{Path: path, Handler: handler}}
}
