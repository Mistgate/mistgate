package dnstunnel

const settingsSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "DNS tunnel (experimental)",
  "type": "object",
  "properties": {
    "base_domain": {
      "type": "string", "maxLength": 134, "default": "",
      "title": "Base domain",
      "description": "A domain you own, ideally a cheap one that is not your brand. Each node gets its own zone under it (a random label in front) that you delegate to the node with two DNS records the panel shows. Port 53 UDP and TCP is fixed.",
      "x-group": "basics", "x-order": 10, "x-critical": true
    },
    "egress": {
      "type": "string", "enum": ["direct", "warp"], "default": "direct",
      "x-enum-labels": {"direct": "Direct", "warp": "WARP"},
      "title": "Exit", "description": "How the node reaches destination servers.",
      "x-group": "advanced", "x-widget": "segmented", "x-order": 20, "x-critical": true
    },
    "max_sessions": {
      "type": "integer", "minimum": 1, "maximum": 255, "default": 64,
      "title": "Sessions per node", "description": "How many devices may be connected to one node at the same time.",
      "x-group": "advanced", "x-order": 30
    },
    "client_resolvers": {
      "type": "array", "items": {"type": "string"}, "maxItems": 24, "uniqueItems": true,
      "default": ["system", "77.88.8.8", "77.88.8.1"],
      "title": "Resolvers for the app",
      "description": "Where the app sends the queries, best first: system (the resolver of the person's network) or an IPv4 address of a public resolver.",
      "x-group": "advanced", "x-order": 40
    }
  }
}`
