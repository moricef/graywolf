package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	// graywolf's SQLite driver, registered as "sqlite"
	_ "github.com/glebarez/go-sqlite"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/moricef/dec406/dec406-web/engine"
)

// dec406 receives the JSON events of a dec406_scan 406 MHz decoder over UDP
// (dec406_scan --json udp://host:port), keeps them in their own SQLite file
// and serves them under /api/dec406/. It is switched on and off from the
// 406 MHz settings page (/api/dec406-settings); -dec406-udp only seeds that
// setting the first time.
type dec406Module struct {
	db     *sql.DB
	store  *engine.Store
	broker *engine.Broker

	scanner *scannerSupervisor

	mu      sync.Mutex
	udp     io.Closer
	cfg     configstore.Dec406Config
	lastErr string
}

// dec406Settings is the settings page's view: the stored settings, the
// UDP listener state and the decoder process state.
type dec406Settings struct {
	configstore.Dec406Config
	SMTPPasswordSet bool          `json:"smtp_password_set"`
	Listening       bool          `json:"listening"`
	Error           string        `json:"error,omitempty"`
	Scanner         scannerStatus `json:"scanner"`
}

func (a *App) wireDec406() error {
	path := a.cfg.Dec406DBPath
	if path == "" {
		path = filepath.Join(filepath.Dir(a.cfg.DBPath), "graywolf-dec406.db")
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err == nil {
		err = db.Ping()
	}
	if err != nil {
		return fmt.Errorf("dec406 database %s: %w", path, err)
	}
	db.SetMaxOpenConns(8)
	broker := engine.NewBroker()
	store, err := engine.NewStore(db, broker)
	if err != nil {
		db.Close()
		return fmt.Errorf("dec406 database %s: %w", path, err)
	}
	a.dec406 = &dec406Module{db: db, store: store, broker: broker,
		scanner: &scannerSupervisor{logger: a.logger, dataDir: filepath.Dir(path)}}
	return nil
}

// apply restarts the UDP listener, then the decoder, with c.
func (m *dec406Module) apply(c configstore.Dec406Config) {
	m.applyListener(c)
	if err := m.scanner.apply(c); err != nil {
		m.mu.Lock()
		m.lastErr = "decoder: " + err.Error()
		m.mu.Unlock()
	}
}

func (m *dec406Module) applyListener(c configstore.Dec406Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.udp != nil {
		m.udp.Close()
		m.udp = nil
	}
	m.cfg = c
	m.lastErr = ""
	if !c.Enabled {
		return
	}
	udp, err := engine.ListenUDP(c.UDPAddr, m.store)
	if err != nil {
		m.lastErr = err.Error()
		return
	}
	m.udp = udp
}

func (m *dec406Module) settings() dec406Settings {
	m.mu.Lock()
	s := dec406Settings{Dec406Config: m.cfg, SMTPPasswordSet: m.cfg.SMTPPassword != "", Listening: m.udp != nil, Error: m.lastErr}
	m.mu.Unlock()
	s.Scanner = m.scanner.status()
	if s.ScannerPath == "" {
		if p, err := exec.LookPath("dec406_scan"); err == nil {
			s.ScannerPath = p
		}
	}
	return s
}

func validDec406(c configstore.Dec406Config) error {
	if _, err := net.ResolveUDPAddr("udp", c.UDPAddr); err != nil {
		return fmt.Errorf("invalid UDP address: %w", err)
	}
	if c.FreqStartMHz < 24 || c.FreqEndMHz > 1800 || c.FreqEndMHz <= c.FreqStartMHz || c.FreqEndMHz-c.FreqStartMHz > 2 {
		return fmt.Errorf("invalid band %g-%g MHz (start < end, at most 2 MHz wide)", c.FreqStartMHz, c.FreqEndMHz)
	}
	for _, v := range []string{c.SMTPServer, c.SMTPUser, c.SMTPPassword, c.Recipients, c.Station, c.ScannerPath} {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("line breaks are not allowed in the settings")
		}
	}
	if c.Enabled && c.ScannerEnabled {
		if err := checkScannerPath(c.ScannerPath); err != nil {
			return fmt.Errorf("decoder: %w", err)
		}
	}
	return nil
}

func (a *App) registerDec406(apiMux *http.ServeMux) {
	m := a.dec406
	if m == nil {
		return
	}
	engine.NewAPI(m.store, m.broker).Mount(apiMux, "/api/dec406")
	apiMux.HandleFunc("GET /api/dec406-settings", func(w http.ResponseWriter, _ *http.Request) {
		writeDec406JSON(w, http.StatusOK, m.settings())
	})
	apiMux.HandleFunc("PUT /api/dec406-settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			configstore.Dec406Config
			// empty: keep the stored password
			SMTPPassword string `json:"smtp_password"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		c := body.Dec406Config
		c.SMTPPassword = body.SMTPPassword
		if c.SMTPPassword == "" {
			old, _, err := a.store.GetDec406Config(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			c.SMTPPassword = old.SMTPPassword
		}
		if c.ScannerPath == "" {
			if p, err := exec.LookPath("dec406_scan"); err == nil {
				c.ScannerPath = p
			}
		}
		if c.UDPAddr == "" {
			c.UDPAddr = configstore.DefaultDec406UDPAddr
		}
		if err := validDec406(c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := a.store.SaveDec406Config(r.Context(), c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		m.apply(c)
		a.logger.Info("dec406 settings", "enabled", c.Enabled, "udp", c.UDPAddr, "decoder", c.ScannerEnabled)
		writeDec406JSON(w, http.StatusOK, m.settings())
	})
	apiMux.HandleFunc("GET /api/dec406-scanner/log", func(w http.ResponseWriter, _ *http.Request) {
		writeDec406JSON(w, http.StatusOK, m.scanner.log())
	})
}

func writeDec406JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (a *App) dec406Component() namedComponent {
	return namedComponent{
		name: "dec406 406 MHz events",
		start: func(ctx context.Context) error {
			m := a.dec406
			if m == nil {
				return nil
			}
			c, found, err := a.store.GetDec406Config(ctx)
			if err != nil {
				return fmt.Errorf("dec406 settings: %w", err)
			}
			if !found && a.cfg.Dec406UDP != "" {
				c = configstore.Dec406Config{Enabled: true, UDPAddr: a.cfg.Dec406UDP}
				if err := a.store.SaveDec406Config(ctx, c); err != nil {
					return fmt.Errorf("dec406 settings: %w", err)
				}
			}
			// mail settings used to be written here for the decoder
			os.Remove(filepath.Join(m.scanner.dataDir, "dec406-mail.txt"))
			a.startDec406Mailer(ctx)
			m.apply(c)
			s := m.settings()
			if s.Error != "" {
				a.logger.Warn("dec406 events", "udp", s.UDPAddr, "err", s.Error)
			} else if s.Enabled {
				a.logger.Info("dec406 events", "udp", s.UDPAddr)
			}
			return nil
		},
		stop: func(context.Context) error {
			m := a.dec406
			if m == nil {
				return nil
			}
			m.apply(configstore.Dec406Config{})
			return m.db.Close()
		},
	}
}
