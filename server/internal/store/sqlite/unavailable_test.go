package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

// TestStoreUnavailable fails every database call of every operation once.
func TestStoreUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		blank bool
	}{{"call fails", false}, {"row is damaged", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := Open(context.Background(), Options{Dir: dir, InstallID: "0123456789abcdef0123456789abcdef"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			f := &storetest.Faults{Blank: tc.blank}
			for _, pool := range []**sql.DB{&s.w, &s.r} {
				old := *pool
				readOnly := pool == &s.r
				*pool = sql.OpenDB(faultConnector{sqlite: old.Driver(), dsn: dsn(dir+"/"+FileName, "rw", defaultBusyTimeout, readOnly), f: f})
				(*pool).SetMaxOpenConns(1)
				_ = old.Close()
			}
			storetest.RunUnavailable(t, s, f)
		})
	}
}

// faultConnector opens SQLite connections whose calls ask f first. When
// f is Blank the calls succeed, and the row f picks has only NULLs instead.
type faultConnector struct {
	sqlite driver.Driver
	dsn    string
	f      *storetest.Faults
}

func (c faultConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.sqlite.Open(c.dsn)
	return faultConn{conn, c}, err
}

// Driver is the driver under the faults.
func (c faultConnector) Driver() driver.Driver { return c.sqlite }

type faultConn struct {
	driver.Conn
	c faultConnector
}

func (c faultConn) step() error {
	if c.c.f.Blank {
		return nil
	}
	return c.c.f.Step()
}

func (c faultConn) Ping(ctx context.Context) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c faultConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	if err := c.step(); err != nil {
		return nil, err
	}
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, o)
	return faultTx{tx, c}, err
}

func (c faultConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.step(); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c faultConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.step(); err != nil {
		return nil, err
	}
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
	if err != nil {
		return nil, err
	}
	return faultRows{rows, c.c}, nil
}

type faultTx struct {
	driver.Tx
	c faultConn
}

// Commit rolls back when it fails, as SQLite does when it can't write.
func (t faultTx) Commit() error {
	if err := t.c.step(); err != nil {
		return errors.Join(err, t.Rollback())
	}
	return t.Tx.Commit()
}

type faultRows struct {
	driver.Rows
	c faultConnector
}

func (r faultRows) Next(dest []driver.Value) error {
	if !r.c.f.Blank {
		if err := r.c.f.Step(); err != nil {
			return err
		}
		return r.Rows.Next(dest)
	}
	if err := r.Rows.Next(dest); err != nil {
		return err
	}
	if r.c.f.Step() != nil {
		clear(dest)
	}
	return nil
}
