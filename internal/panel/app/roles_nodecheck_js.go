//go:build js

package app

import "github.com/mistgate/mistgate/internal/panel/httpserver"

func (*core) nodeCheckAdminHandlers() []httpserver.AdminHandler { return nil }
