//go:build !js

package nodecheck

import (
	"net/http"
	"net/netip"
	"path/filepath"
)

// IPRegionConfig is what the IP region check takes from the panel around it.
type IPRegionConfig struct {
	// ASN looks an address up in the IPtoASN table the panel ships (internal/asndb): the AS number, the country of its registration
	// and its name; 0 when the table has none. It is the panel's own data: nothing is sent anywhere.
	ASN func(addr netip.Addr) (asn uint32, country, org string)
	// DataDir is the panel's data directory; DB-IP's file is kept in <DataDir>/geo. Empty = no DB-IP (and no download).
	DataDir string
	// HTTP fetches the offline data (the DB-IP file and the lists); nil = a client of its own.
	HTTP *http.Client
	urls geoURLs // the addresses of the data: the tests' fake server
}

// SetIPRegion configures the check; it is called once, before Run.
func (s *Service) SetIPRegion(c IPRegionConfig) {
	s.ip = c
	dir := ""
	if c.DataDir != "" {
		dir = filepath.Join(c.DataDir, "geo")
	}
	s.geo = newGeoData(dir, c.HTTP, c.urls, s.now, s.log)
}
