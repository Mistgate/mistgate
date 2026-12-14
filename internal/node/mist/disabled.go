//go:build !mistv1

package mist

import "github.com/mistgate/mistgate/internal/node/engine"

// Factory is nil in the default build. The node neither advertises Mist nor
// binds a port until built with -tags mistv1 and the Mist module.
var Factory engine.Factory
