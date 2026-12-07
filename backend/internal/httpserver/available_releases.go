package httpserver

import "net/http"

// Version discovery reads the signed static update source; GitHub Releases
// remains a publication/download surface, not a runtime API dependency.
func (r *Router) listAvailableReleases(w http.ResponseWriter, req *http.Request) {
	r.scheduleUpdateChecks()
	r.listStaticUpdates(w, req)
}
