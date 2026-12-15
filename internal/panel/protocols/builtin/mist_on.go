//go:build mistv1 && !js

package builtin

import (
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/mist"
)

// tagged are the protocols that exist only in a build with their tag. Mist is offered only by a panel built with
// -tags mistv1, the same tag that puts its engine into the node: a default panel never shows a profile no default node can run.
var tagged = []protocols.Protocol{mist.New()}
