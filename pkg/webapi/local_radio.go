package webapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/chrissnell/graywolf/pkg/gps"
	"github.com/chrissnell/graywolf/pkg/radioota"
)

// @Summary Read or set the local controller's LoRa spreading factors over USB
// @Tags radio-ota
// @ID localRadioSF
// @Accept json
// @Produce json
// @Param body body localRadioSFRequest true "USB port and optional RX/TX spreading factors"
// @Success 200 {object} radioota.LocalSF
// @Security CookieAuth
// @Router /tnc2/local-radio [post]
func (s *Server) localRadioSF(w http.ResponseWriter, r *http.Request) {
	var in localRadioSFRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil || in.Port == "" || (in.RX == nil) != (in.TX == nil) {
		badRequest(w, "select a USB port and provide both SF values, or neither to read")
		return
	}
	portList, err := gps.EnumerateSerialPorts()
	if err != nil {
		s.internalError(w, r, "list serial ports", err)
		return
	}
	var port string
	for _, candidate := range portList {
		if samePort(candidate.Path, in.Port) {
			port = candidate.Path
			break
		}
	}
	if port == "" {
		badRequest(w, "select a detected serial port")
		return
	}
	if err := s.otaBridgeConflict(r, port); err != nil {
		conflict(w, err.Error())
		return
	}
	station, err := s.resolveOurCall(r.Context())
	if err != nil {
		s.internalError(w, r, "read controller callsign", err)
		return
	}
	var want *radioota.LocalSF
	if in.RX != nil {
		if *in.RX < 5 || *in.RX > 12 || *in.TX < 5 || *in.TX > 12 {
			badRequest(w, "spreading factors must be integers from 5 to 12")
			return
		}
		want = &radioota.LocalSF{RX: *in.RX, TX: *in.TX}
	}
	got, err := radioota.ReadLocalSF(r.Context(), port, strings.ToUpper(strings.TrimSpace(station)), want)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, got)
}

type localRadioSFRequest struct {
	Port string `json:"port"`
	RX   *int   `json:"rx_sf,omitempty"`
	TX   *int   `json:"tx_sf,omitempty"`
}
