//go:build js

package provision

import "context"

// rotateNext does nothing: the edge edition has no replacement of the panel's SSH key yet.
func (*Service) rotateNext(context.Context) (bool, error) { return false, nil }
