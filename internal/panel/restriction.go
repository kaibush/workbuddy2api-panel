package panel

import "net/http"

func (p *Panel) restrictionStatus(w http.ResponseWriter, r *http.Request) {
	if p.cfg.RestrictionStatus == nil {
		writeErr(w, http.StatusNotImplemented, "restriction status unavailable")
		return
	}
	writeJSON(w, http.StatusOK, p.cfg.RestrictionStatus())
}
