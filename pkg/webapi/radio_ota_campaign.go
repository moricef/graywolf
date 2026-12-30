package webapi

import (
	"net/http"
)

// @Summary Add one station update to the campaign; nothing is transmitted
// @Tags radio-ota
// @ID addRadioOTACampaignStep
// @Accept application/octet-stream
// @Produce json
// @Param target path string true "Station RF identity"
// @Param expected_version query string true "Expected firmware version"
// @Param firmware body string true "Application image; same options as the firmware endpoint"
// @Success 200 {object} radioota.Campaign
// @Failure 400 {object} webtypes.ErrorResponse
// @Failure 409 {object} webtypes.ErrorResponse "The campaign is running"
// @Security CookieAuth
// @Router /radio-ota/{target}/campaign [post]
func (s *Server) addRadioOTACampaignStep(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	opts, image, ok := s.readRadioOTARequest(w, r, false)
	if !ok {
		return
	}
	c, err := s.ota().AddCampaignStep(target, image, opts)
	if err != nil {
		s.radioOTAError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// @Summary Get the update campaign, null when there is none
// @Tags radio-ota
// @ID getRadioOTACampaign
// @Produce json
// @Success 200 {object} radioota.Campaign
// @Security CookieAuth
// @Router /radio-ota-campaign [get]
func (s *Server) getRadioOTACampaign(w http.ResponseWriter, r *http.Request) {
	if !s.requireRemoteActions(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.ota().Campaign())
}

// @Summary Start or resume the campaign
// @Tags radio-ota
// @ID startRadioOTACampaign
// @Produce json
// @Param from query string false "Earliest local time an update may start, HH:MM"
// @Param to query string false "Latest local time an update may start, HH:MM"
// @Param broadcast query bool false "Send an image once to the stations that take the same one"
// @Param cascade query bool false "Update relays first; each one then sends the image to the stations behind it"
// @Success 200 {object} radioota.Campaign
// @Failure 400 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota-campaign/start [post]
func (s *Server) startRadioOTACampaign(w http.ResponseWriter, r *http.Request) {
	if !s.requireRemoteActions(w) {
		return
	}
	c, err := s.ota().StartCampaign(r.URL.Query().Get("from"), r.URL.Query().Get("to"), r.URL.Query().Get("broadcast") == "true", r.URL.Query().Get("cascade") == "true")
	if err != nil {
		s.radioOTAError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// @Summary Pause the campaign after the running update, or at once
// @Tags radio-ota
// @ID pauseRadioOTACampaign
// @Produce json
// @Param now query bool false "Also pause the running transfer"
// @Success 200 {object} radioota.Campaign
// @Failure 400 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota-campaign/pause [post]
func (s *Server) pauseRadioOTACampaign(w http.ResponseWriter, r *http.Request) {
	if !s.requireRemoteActions(w) {
		return
	}
	c, err := s.ota().PauseCampaign(r.URL.Query().Get("now") == "true")
	if err != nil {
		s.radioOTAError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// @Summary Remove a campaign that is not running, with the images it kept
// @Tags radio-ota
// @ID removeRadioOTACampaign
// @Produce json
// @Success 200 {object} radioota.Campaign "null: no campaign is left"
// @Failure 409 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota-campaign [delete]
func (s *Server) removeRadioOTACampaign(w http.ResponseWriter, r *http.Request) {
	if !s.requireRemoteActions(w) {
		return
	}
	if err := s.ota().RemoveCampaign(); err != nil {
		s.radioOTAError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nil)
}
