// Package pagereach is what the user page may say about a node's checks: the short, address-free summary that the page's server table
// unfolds ("what opens on this server"). It holds only the neutral types and the source's interface, so that the node checks (VPS only,
// internal/panel/nodecheck) can fill them and the page (internal/panel/subs, also built for the edge) can read them without either
// importing the other.
//
// Nothing here is an address, a node name or an id other than the one the page already shows for the node: the source is asked by those ids
// and answers by them.
package pagereach

import "context"

// The services the page names, in the order it lists them. Each is judged from the site checks of the node (internal/panel/nodecheck/sites.go)
// and the flags of its IP region check.
const (
	YouTube   = "youtube"
	Discord   = "discord"
	Telegram  = "telegram"
	ChatGPT   = "chatgpt"
	Netflix   = "netflix"
	Instagram = "instagram"
	Spotify   = "spotify"
	Google    = "google" // Google search without the captcha
)

// Services lists them in the page's order.
var Services = []string{YouTube, Discord, Telegram, ChatGPT, Netflix, Instagram, Spotify, Google}

// The states of a service on a node.
const (
	Open    = "open"    // it opens
	Partial = "partial" // it opens, not all of it (Netflix: only its own series)
	Closed  = "closed"  // it does not open
	Unknown = "unknown" // not checked, or the check is old or has no say
)

// The words that explain a state, when there is one.
const (
	DetailOriginalsOnly = "originals_only" // Partial: Netflix shows only its own productions
	DetailCaptcha       = "captcha"        // Closed: the search asks for a captcha
)

// The states of "from Russia": the TSPU matrix's verdict for the node's main port.
const (
	RuOK      = "ok"      // reached from nearly everywhere
	RuPart    = "part"    // from some providers only
	RuBad     = "bad"     // from few places
	RuUnknown = "unknown" // no fresh data
)

// Service is the state of one service on one node.
type Service struct {
	State  string
	Detail string
}

// Node is what the checks say of one node, as the page may tell it.
type Node struct {
	// Services holds every id of Services; one that was not judged is Unknown.
	Services map[string]Service
	// SitesAtUnix is when the site check that the services come from finished; 0 when no fresh check says anything.
	SitesAtUnix int64
	// SeenCountry is the country the address databases put the node in (ISO 3166-1 alpha-2), "" when they do not agree or it is not known.
	SeenCountry string
	// Ru is the "from Russia" state (RuOK, RuPart, RuBad or RuUnknown).
	Ru string
	// SpeedMbit is the download speed to the fleet's own node in Russia, megabits a second, whole; 0 when there is no fresh measurement.
	SpeedMbit int
	// SpeedAtUnix is when it was measured; 0 with SpeedMbit.
	SpeedAtUnix int64
}

// Checked says some part of the node has a fresh check to show.
func (n Node) Checked() bool {
	if n.SitesAtUnix != 0 || n.SpeedMbit > 0 || n.SeenCountry != "" || n.Ru != "" && n.Ru != RuUnknown {
		return true
	}
	return false
}

// Source supplies the checks of nodes by node id. A node it knows nothing of is not in the answer. An error is the source's failure: the page
// shows no checks and goes on.
type Source interface {
	PageReach(ctx context.Context, nodeIDs []string) (map[string]Node, error)
}
