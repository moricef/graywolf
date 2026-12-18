package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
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

	mu      sync.Mutex
	udp     io.Closer
	cfg     configstore.Dec406Config
	lastErr string
}

type dec406Settings struct {
	Enabled   bool   `json:"enabled"`
	UDPAddr   string `json:"udp_addr"`
	Listening bool   `json:"listening"`
	Error     string `json:"error,omitempty"`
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
	a.dec406 = &dec406Module{db: db, store: store, broker: broker}
	return nil
}

// apply stops the UDP listener and starts it again on the saved address
// if the module is enabled.
func (m *dec406Module) apply(c configstore.Dec406Config) {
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
	defer m.mu.Unlock()
	return dec406Settings{Enabled: m.cfg.Enabled, UDPAddr: m.cfg.UDPAddr, Listening: m.udp != nil, Error: m.lastErr}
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
		var body dec406Settings
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		c := configstore.Dec406Config{Enabled: body.Enabled, UDPAddr: body.UDPAddr}
		if c.UDPAddr == "" {
			c.UDPAddr = configstore.DefaultDec406UDPAddr
		}
		if _, err := net.ResolveUDPAddr("udp", c.UDPAddr); err != nil {
			http.Error(w, "invalid UDP address: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := a.store.SaveDec406Config(r.Context(), c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		m.apply(c)
		a.logger.Info("dec406 settings", "enabled", c.Enabled, "udp", c.UDPAddr)
		writeDec406JSON(w, http.StatusOK, m.settings())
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
