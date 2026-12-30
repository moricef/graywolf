package webapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/radioota"
)

func (s *Server) ota() *radioota.Service {
	s.otaInit.Do(func() {
		path := s.configDBPath
		if path == "" {
			path = "graywolf.db"
		}
		s.radioOTA = radioota.New(filepath.Join(filepath.Dir(path), "radio-ota"), nil)
		s.radioOTA.SetControlKeyResolver(func(rf, signed string) (string, error) {
			if s.remoteActions == nil {
				return "", errors.New("authenticated control is unavailable")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			credential, err := s.remoteActions.Commands().GetByTarget(ctx, rf)
			if err != nil {
				return "", err
			}
			if credential.SignedTarget != signed {
				return "", errors.New("relay signed identity mismatch")
			}
			return credential.SecretBase64URL, nil
		})
		s.radioOTA.SetStationKeyResolver(func(rf string) (string, string, error) {
			if s.remoteActions == nil {
				return "", "", errors.New("authenticated control is unavailable")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			credential, err := s.remoteActions.Commands().GetByTarget(ctx, rf)
			if err != nil {
				return "", "", err
			}
			if credential.SignedTarget == "" {
				return "", "", errors.New("control key has no signed identity")
			}
			return credential.SignedTarget, credential.SecretBase64URL, nil
		})
		s.radioOTA.SetLauncher(s.launchStoredRadioOTA)
		s.radioOTA.SetGroupLauncher(s.launchRadioOTAGroup)
		s.radioOTA.SetCommandSigner(func(rf, signed, controller, command string) (string, uint64, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if s.remoteActions == nil {
				return "", 0, errors.New("authenticated control is unavailable")
			}
			credential, err := s.remoteActions.Commands().GetByTarget(ctx, rf)
			if err != nil {
				return "", 0, fmt.Errorf("install a control key for RF recipient %s before preparing this route", rf)
			}
			if credential.SignedTarget != signed {
				return "", 0, fmt.Errorf("signed identity for %s must be %s", rf, signed)
			}
			return s.remoteActions.Commands().ReserveEnvelope(ctx, rf, controller, command)
		})
	})
	return s.radioOTA
}

// GuardRadioConfig serializes changes that could compete for an OTA serial bridge.
func (s *Server) GuardRadioConfig(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.otaPorts.Lock()
		defer s.otaPorts.Unlock()
		if s.ota().Active() {
			conflict(w, "Radio interface settings are locked during the OTA transfer")
			return
		}
		next(w, r)
	}
}

// SetRadioOTATNC2Device supplies the effective TNC2 port, including legacy flags.
func (s *Server) SetRadioOTATNC2Device(f func() string) { s.otaTNC2Device = f }
func samePort(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	clean := func(p string) string {
		if v, e := filepath.EvalSymlinks(p); e == nil {
			p = v
		}
		if v, e := filepath.Abs(p); e == nil {
			p = v
		}
		return strings.ToLower(filepath.Clean(p))
	}
	return clean(a) == clean(b)
}
func (s *Server) otaBridgeConflict(ctx context.Context, port string) error {
	if s.otaTNC2Device != nil && samePort(port, s.otaTNC2Device()) {
		return errors.New("this port is already assigned to the TNC2 transceiver; select a separate USB port for OTA")
	}
	cfg, _, err := s.store.GetTNC2Config(ctx)
	if err != nil {
		return err
	}
	if samePort(port, cfg.SerialDevice) {
		return errors.New("this port is assigned to TNC2")
	}
	rows, err := s.store.ListKissInterfaces(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Enabled && row.InterfaceType == configstore.KissTypeSerial && samePort(port, row.Device) {
			return errors.New("this port is assigned to an enabled KISS interface")
		}
	}
	gps, err := s.store.GetGPSConfig(ctx)
	if err != nil {
		return err
	}
	if gps != nil && gps.Enabled && gps.SourceType == "serial" && samePort(port, gps.Device) {
		return errors.New("this port is assigned to GPS")
	}
	beacons, err := s.store.ListBeacons(ctx)
	if err != nil {
		return err
	}
	for _, beacon := range beacons {
		if samePort(port, beacon.WeatherDevice) {
			return errors.New("this port is assigned to a weather receiver")
		}
	}
	return nil
}
func (s *Server) registerRadioOTA(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tnc2/local-radio", s.GuardRadioConfig(s.localRadioSF))
	mux.HandleFunc("GET /api/radio-ota/{target}", s.getRadioOTA)
	mux.HandleFunc("PUT /api/radio-ota/{target}/settings", s.saveRadioOTA)
	mux.HandleFunc("POST /api/radio-ota/{target}/firmware", s.startRadioOTA)
	mux.HandleFunc("POST /api/radio-ota/{target}/preflight", s.preflightRadioOTA)
	mux.HandleFunc("POST /api/radio-ota/{target}/delta-base", s.addRadioOTADeltaBase)
	mux.HandleFunc("POST /api/radio-ota/{target}/delta", s.createRadioOTADelta)
	mux.HandleFunc("POST /api/radio-ota/{target}/pause", s.pauseRadioOTA)
	mux.HandleFunc("POST /api/radio-ota/{target}/restart-server", s.restartRadioOTAServer)
	mux.HandleFunc("POST /api/radio-ota/{target}/route-key/reveal", s.revealRadioOTARouteKey)
	mux.HandleFunc("POST /api/radio-ota/{target}/campaign", s.addRadioOTACampaignStep)
	mux.HandleFunc("GET /api/radio-ota-campaign", s.getRadioOTACampaign)
	mux.HandleFunc("POST /api/radio-ota-campaign/start", s.startRadioOTACampaign)
	mux.HandleFunc("POST /api/radio-ota-campaign/pause", s.pauseRadioOTACampaign)
	mux.HandleFunc("DELETE /api/radio-ota-campaign", s.removeRadioOTACampaign)
	mux.HandleFunc("GET /api/radio-ota-signing-key", s.getRadioOTASigningKey)
	mux.HandleFunc("POST /api/radio-ota-signing-key", s.generateRadioOTASigningKey)
	mux.HandleFunc("GET /api/radio-ota-signing-key/export", s.exportRadioOTASigningKey)
	mux.HandleFunc("POST /api/radio-ota-signing-key/import", s.importRadioOTASigningKey)
	mux.HandleFunc("DELETE /api/radio-ota-signing-key", s.removeRadioOTASigningKey)
}

// Operator key that signs radio update manifests. The seed leaves Graywolf
// only through the export, which is the backup to keep offline.

// @Summary Get the OTA signing key (public part)
// @Tags radio-ota
// @ID getRadioOTASigningKey
// @Produce json
// @Success 200 {object} radioota.SigningKeyInfo
// @Security CookieAuth
// @Router /radio-ota-signing-key [get]
func (s *Server) getRadioOTASigningKey(w http.ResponseWriter, r *http.Request) {
	info, err := s.ota().SigningKeyInfo()
	if err != nil {
		s.internalError(w, r, "read OTA signing key", err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// @Summary Create the OTA signing key
// @Tags radio-ota
// @ID generateRadioOTASigningKey
// @Accept json
// @Produce json
// @Param body body object true "key_id 1-255"
// @Success 200 {object} radioota.SigningKeyInfo
// @Failure 409 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota-signing-key [post]
func (s *Server) generateRadioOTASigningKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		KeyID int `json:"key_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil || body.KeyID < 1 || body.KeyID > 255 {
		badRequest(w, "key_id must be 1-255")
		return
	}
	info, err := s.ota().GenerateSigningKey(byte(body.KeyID))
	if err != nil {
		conflict(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// @Summary Export the OTA signing key backup (secret)
// @Tags radio-ota
// @ID exportRadioOTASigningKey
// @Produce json
// @Success 200 {object} radioota.SigningKey
// @Failure 409 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota-signing-key/export [get]
func (s *Server) exportRadioOTASigningKey(w http.ResponseWriter, r *http.Request) {
	b, err := s.ota().ExportSigningKey()
	if err != nil {
		conflict(w, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="graywolf-ota-signing-key.json"`)
	w.WriteHeader(http.StatusOK)
	w.Write(append(b, '\n'))
}

// @Summary Restore the OTA signing key from a backup
// @Tags radio-ota
// @ID importRadioOTASigningKey
// @Accept json
// @Produce json
// @Success 200 {object} radioota.SigningKeyInfo
// @Failure 400 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota-signing-key/import [post]
func (s *Server) importRadioOTASigningKey(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		badRequest(w, "key file too large")
		return
	}
	info, err := s.ota().ImportSigningKey(b)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// @Summary Remove the OTA signing key
// @Tags radio-ota
// @ID removeRadioOTASigningKey
// @Success 200 {object} radioota.SigningKeyInfo
// @Security CookieAuth
// @Router /radio-ota-signing-key [delete]
func (s *Server) removeRadioOTASigningKey(w http.ResponseWriter, r *http.Request) {
	if err := s.ota().RemoveSigningKey(); err != nil {
		s.internalError(w, r, "remove OTA signing key", err)
		return
	}
	writeJSON(w, http.StatusOK, radioota.SigningKeyInfo{})
}
func (s *Server) otaTarget(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !s.requireRemoteActions(w) {
		return "", false
	}
	target := strings.ToUpper(strings.TrimSpace(r.PathValue("target")))
	if _, err := s.remoteActions.Commands().GetByTarget(r.Context(), target); err != nil {
		notFound(w)
		return "", false
	}
	return target, true
}

// @Summary Get radio OTA station settings and progress
// @Tags radio-ota
// @ID getRadioOTA
// @Produce json
// @Param target path string true "Station RF identity"
// @Success 200 {object} map[string]interface{}
// @Security CookieAuth
// @Router /radio-ota/{target} [get]
func (s *Server) getRadioOTA(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	cfg, err := s.ota().Settings(target)
	if err != nil {
		s.internalError(w, r, "read OTA settings", err)
		return
	}
	credential, err := s.remoteActions.Commands().GetByTarget(r.Context(), target)
	if err != nil {
		notFound(w)
		return
	}
	source, err := s.resolveOurCall(r.Context())
	if err != nil {
		s.internalError(w, r, "read controller identity", err)
		return
	}
	stablePorts := []map[string]string{}
	links, _ := filepath.Glob("/dev/serial/by-id/*")
	for _, link := range links {
		device, e := filepath.EvalSymlinks(link)
		if e == nil {
			stablePorts = append(stablePorts, map[string]string{"path": link, "description": "Stable USB serial link → " + filepath.Base(device)})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"stable_ports": stablePorts, "controller": source, "signed_target": credential.SignedTarget, "settings": cfg, "job": s.ota().Status(target), "engine_ready": true, "engine_error": "", "engine": "native-go"})
}

// @Summary Save radio OTA station settings
// @Tags radio-ota
// @ID saveRadioOTA
// @Accept json
// @Produce json
// @Param target path string true "Station RF identity"
// @Param body body radioota.Settings true "Radio settings; blank route secret preserves existing secret"
// @Success 200 {object} radioota.Settings
// @Security CookieAuth
// @Router /radio-ota/{target}/settings [put]
// resolveRelayIdentities lets the operator name each relay by the RF name it
// is heard under. The relay's control key already records its signed
// identity (its Station-tab Callsign-SSID): use it for the route and keep the
// typed name as the RF recipient when the two differ. A name without a
// control key is left unchanged; route preparation then reports the missing key.
func (s *Server) resolveRelayIdentities(ctx context.Context, cfg radioota.Settings) radioota.Settings {
	if cfg.Via == "" || s.remoteActions == nil {
		return cfg
	}
	lookup := func(name string) (string, bool) {
		row, err := s.remoteActions.Commands().GetByTarget(ctx, strings.ToUpper(strings.TrimSpace(name)))
		if err != nil || row.SignedTarget == "" {
			return "", false
		}
		return row.SignedTarget, true
	}
	name := cfg.RelayRecipient
	if name == "" {
		name = cfg.Via
	}
	if signed, ok := lookup(name); ok {
		cfg.Via, cfg.RelayRecipient = signed, strings.ToUpper(strings.TrimSpace(name))
		if cfg.RelayRecipient == signed {
			cfg.RelayRecipient = ""
		}
	}
	if len(cfg.Chain) == 0 {
		// Keep an absent chain absent: a nil/empty difference would look like
		// a settings change and mark a ready preparation stale.
		return cfg
	}
	chain := make([]radioota.Hop, len(cfg.Chain))
	copy(chain, cfg.Chain)
	for i, hop := range chain {
		hopName := hop.Recipient
		if hopName == "" {
			hopName = hop.Callsign
		}
		if signed, ok := lookup(hopName); ok {
			chain[i].Callsign, chain[i].Recipient = signed, strings.ToUpper(strings.TrimSpace(hopName))
			if chain[i].Recipient == signed {
				chain[i].Recipient = ""
			}
		}
	}
	cfg.Chain = chain
	return cfg
}

func (s *Server) saveRadioOTA(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	cfg, err := decodeJSON[radioota.Settings](r)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	s.otaPorts.Lock()
	defer s.otaPorts.Unlock()
	if err = s.otaBridgeConflict(r.Context(), cfg.Bridge); err != nil {
		conflict(w, err.Error())
		return
	}
	cfg = s.resolveRelayIdentities(r.Context(), cfg)
	if err = s.ota().Save(target, cfg); err != nil {
		if errors.Is(err, radioota.ErrBusy) {
			conflict(w, err.Error())
		} else {
			badRequest(w, err.Error())
		}
		return
	}
	cfg, _ = s.ota().Settings(target)
	writeJSON(w, http.StatusOK, cfg)
}

// @Summary Upload firmware and start an OTA job on the Graywolf host
// @Tags radio-ota
// @ID startRadioOTA
// @Accept application/octet-stream
// @Produce json
// @Param target path string true "Station RF identity"
// @Param expected_version query string true "Expected firmware version reported by the target after reboot"
// @Param replace_existing query boolean false "Explicitly discard the old inactive candidate and its resume point"
// @Param allow_older query boolean false "Accept a firmware version older than the one the station runs"
// @Param require_offline query boolean false "Require target Wi-Fi off and no active IP interface"
// @Param exercise_confirm_timeout query boolean false "Validation only: withhold confirmation, observe rollback, reactivate and confirm"
// @Param delta_base query string false "SHA-256 of the running image: send the patch created from it instead of the complete image"
// @Param delta_slot query integer false "Image depot slot (1 or 2) that holds the patch on 8 MB boards; default 1"
// @Param firmware body string true "ESP32 application firmware binary"
// @Success 202 {object} radioota.Job
// @Security CookieAuth
// @Router /radio-ota/{target}/firmware [post]
func (s *Server) startRadioOTA(w http.ResponseWriter, r *http.Request) {
	s.startRadioOTAJob(w, r, false)
}

// @Summary Prepare and verify a LoRa OTA route without transferring firmware
// @Tags radio-ota
// @ID preflightRadioOTA
// @Accept application/octet-stream
// @Produce json
// @Param target path string true "Station RF identity"
// @Param expected_version query string true "Expected candidate firmware version"
// @Param delta_manifest query string false "Signed 168-byte delta manifest, unpadded base64url. Verify the running base only."
// @Param firmware body string true "Image to validate locally; no firmware blocks transmitted"
// @Success 202 {object} radioota.Job
// @Security CookieAuth
// @Router /radio-ota/{target}/preflight [post]
func (s *Server) preflightRadioOTA(w http.ResponseWriter, r *http.Request) {
	s.startRadioOTAJob(w, r, true)
}

func (s *Server) startRadioOTAJob(w http.ResponseWriter, r *http.Request, preflight bool) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	opts, image, ok := s.readRadioOTARequest(w, r, preflight)
	if !ok {
		return
	}
	job, err := s.launchRadioOTA(r.Context(), target, image, opts)
	if err != nil {
		s.radioOTAError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

// readRadioOTARequest reads the firmware and the options of the update window.
func (s *Server) readRadioOTARequest(w http.ResponseWriter, r *http.Request, preflight bool) (radioota.Options, []byte, bool) {
	var none radioota.Options
	opts := radioota.Options{PrepareRoute: true, PreflightOnly: preflight, ExpectedVersion: strings.TrimSpace(r.URL.Query().Get("expected_version")), ServeFrom: strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("serve_from"))), ImageBoard: strings.TrimSpace(r.URL.Query().Get("image_board"))}
	if values, present := r.URL.Query()["delta_manifest"]; present {
		if !preflight || len(values) != 1 || len(values[0]) != 224 {
			badRequest(w, "delta_manifest requires one signed manifest for preparation only")
			return none, nil, false
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(values[0])
		if err != nil || len(raw) != 168 {
			badRequest(w, "invalid delta_manifest encoding")
			return none, nil, false
		}
		opts.DeltaManifest = (*[168]byte)(raw)
	}
	if v := r.URL.Query().Get("depot_slot"); v != "" {
		slot, err := strconv.Atoi(v)
		if err != nil || slot < 1 || slot > 2 {
			badRequest(w, "depot_slot must be 1 or 2")
			return none, nil, false
		}
		opts.DepotSlot = slot
	}
	if v := r.URL.Query().Get("delta_base"); v != "" {
		opts.DeltaBase = strings.ToLower(strings.TrimSpace(v))
	}
	if v := r.URL.Query().Get("delta_slot"); v != "" {
		slot, err := strconv.Atoi(v)
		if err != nil || slot < 1 || slot > 2 {
			badRequest(w, "delta_slot must be 1 or 2")
			return none, nil, false
		}
		opts.DeltaSlot = slot
	}
	for name, dst := range map[string]*bool{"replace_existing": &opts.ReplaceExisting, "require_offline": &opts.RequireOffline, "exercise_confirm_timeout": &opts.ExerciseConfirmTimeout, "unsigned": &opts.Unsigned, "allow_older": &opts.AllowOlder} {
		if values, present := r.URL.Query()[name]; present {
			if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
				badRequest(w, "invalid boolean option: "+name)
				return none, nil, false
			}
			*dst, _ = strconv.ParseBool(values[0])
		}
	}
	if err := opts.Validate(); err != nil {
		badRequest(w, err.Error())
		return none, nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, radioota.MaxImage)
	image, err := io.ReadAll(r.Body)
	if err != nil {
		badRequest(w, "firmware exceeds the application slot size")
		return none, nil, false
	}
	return opts, image, true
}

var errOTANoStation = errors.New("this station has no control key")

type otaConflict struct{ error }
type otaInternal struct {
	what string
	err  error
}

func (e otaInternal) Error() string { return e.what + ": " + e.err.Error() }

func (s *Server) radioOTAError(w http.ResponseWriter, r *http.Request, err error) {
	var busy otaConflict
	var internal otaInternal
	switch {
	case errors.Is(err, errOTANoStation):
		notFound(w)
	case errors.As(err, &internal):
		s.internalError(w, r, internal.what, internal.err)
	case errors.As(err, &busy), errors.Is(err, radioota.ErrBusy), errors.Is(err, radioota.ErrCampaignRunning):
		conflict(w, err.Error())
	default:
		badRequest(w, err.Error())
	}
}

// launchRadioOTAGroup reserves the controller port for one shared transfer.
func (s *Server) launchRadioOTAGroup(targets []string, start func(source string) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	source, err := s.resolveOurCall(ctx)
	if err != nil {
		return err
	}
	s.otaPorts.Lock()
	defer s.otaPorts.Unlock()
	for _, target := range targets {
		cfg, err := s.ota().Settings(target)
		if err != nil {
			return err
		}
		if err = s.otaBridgeConflict(ctx, cfg.Bridge); err != nil {
			return err
		}
	}
	return start(source)
}

// launchStoredRadioOTA starts one update of a campaign.
func (s *Server) launchStoredRadioOTA(target string, image []byte, opts radioota.Options) (*radioota.Job, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.launchRadioOTA(ctx, target, image, opts)
}

// launchRadioOTA resolves the stored identities and starts one update. The
// update window and the campaigns share it.
func (s *Server) launchRadioOTA(ctx context.Context, target string, image []byte, opts radioota.Options) (*radioota.Job, error) {
	if s.remoteActions == nil {
		return nil, errors.New("authenticated control is unavailable")
	}
	credential, err := s.remoteActions.Commands().GetByTarget(ctx, target)
	if err != nil {
		return nil, errOTANoStation
	}
	source, err := s.resolveOurCall(ctx)
	if err != nil {
		return nil, otaInternal{"read controller identity", err}
	}
	s.otaPorts.Lock()
	defer s.otaPorts.Unlock()
	cfg, err := s.ota().Settings(target)
	if err != nil {
		return nil, otaInternal{"read OTA settings", err}
	}
	// Settings saved before relay names were resolved, or a relay whose control
	// key changed since: route with the identities the keys record now.
	if resolved := s.resolveRelayIdentities(ctx, cfg); !reflect.DeepEqual(resolved, cfg) {
		if err = s.ota().Save(target, resolved); err != nil {
			return nil, err
		}
		if cfg, err = s.ota().Settings(target); err != nil {
			return nil, otaInternal{"read OTA settings", err}
		}
	}
	if err = s.otaBridgeConflict(ctx, cfg.Bridge); err != nil {
		return nil, otaConflict{err}
	}
	if cfg.Via != "" {
		rf := cfg.RelayRecipient
		if rf == "" {
			rf = cfg.Via
		}
		relayCredential, e := s.remoteActions.Commands().GetByTarget(ctx, rf)
		if e != nil {
			return nil, errors.New("install the relay control key with its RF recipient and signed Callsign-SSID before preparing this route")
		}
		if relayCredential.SignedTarget == credential.SignedTarget {
			if rf == target || rf == source || rf == credential.SignedTarget || (cfg.Via != rf && cfg.Via != credential.SignedTarget) {
				return nil, errors.New("select a distinct tactical RF recipient for the shared-identity relay")
			}
			if len(cfg.Chain) != 0 || (cfg.TargetNormal != nil && *cfg.TargetNormal != cfg.Normal) {
				return nil, errors.New("a shared station identity requires one relay on the common service profile")
			}
			if relayCredential.SecretBase64URL == credential.SecretBase64URL {
				return nil, errors.New("use distinct command keys for stations sharing a signed identity; the route key remains common")
			}
			opts.SharedRelayRF = rf
		} else if relayCredential.SignedTarget != cfg.Via {
			// Unreachable once identities are resolved above; kept as a guard.
			return nil, errors.New("relay " + rf + ": its control key uses " + relayCredential.SignedTarget + ", the route uses " + cfg.Via)
		}
		if rf == target || cfg.Via == source {
			return nil, errors.New("controller, relay and target must be distinct stations")
		}
	}
	if opts.PreflightOnly {
		opts.ReplaceExisting = false
		opts.RequireOffline = false
		opts.ExerciseConfirmTimeout = false
	}
	return s.ota().Start(target, source, credential.SignedTarget, credential.SecretBase64URL, image, opts)
}

// @Summary Pause a radio OTA job before activation
// @Tags radio-ota
// @ID pauseRadioOTA
// @Produce json
// @Param target path string true "Station RF identity"
// @Success 200 {object} radioota.Job
// @Security CookieAuth
// @Router /radio-ota/{target}/pause [post]
func (s *Server) pauseRadioOTA(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	if err := s.ota().Pause(target); err != nil {
		conflict(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.ota().Status(target))
}

// restartRadioOTAServer restarts the station serving a running transfer.
//
// @Summary Restart the serving station
// @Tags radio-ota
// @Param target path string true "Target station"
// @Success 200 {object} radioota.Job
// @Failure 409 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @ID restartRadioOTAServer
// @Router /radio-ota/{target}/restart-server [post]
func (s *Server) restartRadioOTAServer(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	if err := s.ota().RestartServer(target); err != nil {
		conflict(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.ota().Status(target))
}

// @Summary Keep a firmware file as the base of a delta update
// @Tags radio-ota
// @ID addRadioOTADeltaBase
// @Accept application/octet-stream
// @Produce json
// @Param target path string true "Station RF identity"
// @Param firmware body string true "Application image the station runs"
// @Success 200 {object} map[string]string
// @Failure 400 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @Router /radio-ota/{target}/delta-base [post]
func (s *Server) addRadioOTADeltaBase(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	base, err := io.ReadAll(http.MaxBytesReader(w, r.Body, radioota.MaxImage))
	if err != nil {
		badRequest(w, "firmware exceeds the application slot size")
		return
	}
	sum, err := s.ota().AddDeltaBase(target, base)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"base_sha256": sum})
}

// @Summary Create and sign the delta patch to a firmware image; nothing is transmitted
// @Tags radio-ota
// @ID createRadioOTADelta
// @Accept application/octet-stream
// @Produce json
// @Param target path string true "Station RF identity"
// @Param expected_version query string true "Version of the final image"
// @Param base_sha256 query string false "Base image; default: the image reported by the station in its last attempt"
// @Param firmware body string true "Final ESP32 application image"
// @Success 200 {object} radioota.DeltaPackage
// @Failure 400 {object} webtypes.ErrorResponse
// @Failure 409 {object} webtypes.ErrorResponse "Graywolf does not hold the base image"
// @Security CookieAuth
// @Router /radio-ota/{target}/delta [post]
func (s *Server) createRadioOTADelta(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	image, err := io.ReadAll(http.MaxBytesReader(w, r.Body, radioota.MaxImage))
	if err != nil {
		badRequest(w, "firmware exceeds the application slot size")
		return
	}
	q := r.URL.Query()
	pkg, err := s.ota().CreateDelta(target, q.Get("base_sha256"), strings.TrimSpace(q.Get("expected_version")), image)
	if errors.Is(err, radioota.ErrUnknownBase) {
		conflict(w, err.Error())
		return
	}
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pkg)
}

// revealRadioOTARouteKey returns the saved route key for provisioning a board.
//
// @Summary Reveal the saved route key
// @Tags radio-ota
// @Param target path string true "Target station"
// @Success 200 {object} map[string]string
// @Failure 409 {object} webtypes.ErrorResponse
// @Security CookieAuth
// @ID revealRadioOTARouteKey
// @Router /radio-ota/{target}/route-key/reveal [post]
func (s *Server) revealRadioOTARouteKey(w http.ResponseWriter, r *http.Request) {
	target, ok := s.otaTarget(w, r)
	if !ok {
		return
	}
	key, err := s.ota().RevealRouteKey(target)
	if err != nil {
		conflict(w, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"route_secret": key})
}
