package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"

	// graywolf's SQLite driver, registered as "sqlite"
	_ "github.com/glebarez/go-sqlite"

	"github.com/moricef/dec406/dec406-web/engine"
)

// dec406 receives the JSON events of a dec406_scan 406 MHz decoder over UDP
// (dec406_scan --json udp://host:port), keeps them in their own SQLite file
// and serves them under /api/dec406/. Disabled unless -dec406-udp is given.
type dec406Module struct {
	db     *sql.DB
	store  *engine.Store
	broker *engine.Broker
	udp    io.Closer
}

func (a *App) wireDec406() error {
	if a.cfg.Dec406UDP == "" {
		return nil
	}
	db, err := sql.Open("sqlite", a.cfg.Dec406DBPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err == nil {
		err = db.Ping()
	}
	if err != nil {
		return fmt.Errorf("dec406 database %s: %w", a.cfg.Dec406DBPath, err)
	}
	db.SetMaxOpenConns(8)
	broker := engine.NewBroker()
	store, err := engine.NewStore(db, broker)
	if err != nil {
		db.Close()
		return fmt.Errorf("dec406 database %s: %w", a.cfg.Dec406DBPath, err)
	}
	a.dec406 = &dec406Module{db: db, store: store, broker: broker}
	return nil
}

func (a *App) registerDec406(apiMux *http.ServeMux) {
	if a.dec406 != nil {
		engine.NewAPI(a.dec406.store, a.dec406.broker).Mount(apiMux, "/api/dec406")
	}
}

func (a *App) dec406Component() namedComponent {
	return namedComponent{
		name: "dec406 406 MHz events",
		start: func(context.Context) error {
			if a.dec406 == nil {
				return nil
			}
			c, err := engine.ListenUDP(a.cfg.Dec406UDP, a.dec406.store)
			if err != nil {
				return fmt.Errorf("dec406 udp %s: %w", a.cfg.Dec406UDP, err)
			}
			a.dec406.udp = c
			a.logger.Info("dec406 events", "udp", a.cfg.Dec406UDP, "db", a.cfg.Dec406DBPath)
			return nil
		},
		stop: func(context.Context) error {
			if a.dec406 == nil {
				return nil
			}
			if a.dec406.udp != nil {
				a.dec406.udp.Close()
			}
			return a.dec406.db.Close()
		},
	}
}
