//go:build js

package app

// The Cloudflare edition has no ad blocking: a Worker has no room to download and parse the lists. No node is told of a
// list, so none fetches one.
func (k *core) addAdblock() {}
