package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	_ "github.com/mattn/go-sqlite3"
	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type database struct{ *sql.DB }

func openDatabase(dir string) (*database, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "gateway.sqlite"))
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite3", u.String()+"?_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE IF NOT EXISTS configuration(id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, body BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS virtual_keys(id TEXT PRIMARY KEY, tenant TEXT NOT NULL, name TEXT NOT NULL, digest BLOB UNIQUE NOT NULL, created INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS ledger(tenant TEXT PRIMARY KEY,minute INTEGER NOT NULL,tokens INTEGER NOT NULL,cost REAL NOT NULL);
 CREATE TABLE IF NOT EXISTS sessions(tenant TEXT NOT NULL,id TEXT NOT NULL,version INTEGER NOT NULL,messages BLOB NOT NULL,PRIMARY KEY(tenant,id));
 CREATE TABLE IF NOT EXISTS calls(id INTEGER PRIMARY KEY,ts INTEGER NOT NULL,request TEXT NOT NULL,tenant TEXT NOT NULL,agent TEXT NOT NULL,model TEXT NOT NULL,input INTEGER NOT NULL,output INTEGER NOT NULL,cost REAL NOT NULL,latency INTEGER NOT NULL,cached INTEGER NOT NULL,status TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS calls_ts ON calls(ts);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &database{db}, nil
}
func (d *database) Reserve(tenant string, p gateway.Policy, u gateway.Usage, imgs int) (func(gateway.Usage, int) error, error) {
	minute := time.Now().Unix() / 60
	n := u.Input + u.Output
	amount := gateway.EstimatedCost(p, u, imgs)
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO ledger VALUES(?,?,0,0) ON CONFLICT(tenant) DO NOTHING", tenant, minute); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE ledger SET tokens=(CASE WHEN minute=? THEN tokens ELSE 0 END)+?,minute=?,cost=cost+? WHERE tenant=? AND (?=0 OR (CASE WHEN minute=? THEN tokens ELSE 0 END)+?<=?) AND (?=0 OR cost+?<=?)`, minute, n, minute, amount, tenant, p.TokensPerMinute, minute, n, p.TokensPerMinute, p.BudgetUSD, amount, p.BudgetUSD)
	if err != nil {
		return nil, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if rows != 1 {
		return nil, gateway.ErrLimit
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return func(actual gateway.Usage, count int) error {
		_, err := d.Exec("UPDATE ledger SET tokens=tokens+CASE WHEN minute=? THEN ? ELSE 0 END,cost=max(0,cost+?) WHERE tenant=?", minute, actual.Input+actual.Output-n, gateway.EstimatedCost(p, actual, count)-amount, tenant)
		return err
	}, nil
}
func (d *database) Load(ctx context.Context, s agent.Session) (agent.State, error) {
	var state agent.State
	var b []byte
	err := d.QueryRowContext(ctx, "SELECT version,messages FROM sessions WHERE tenant=? AND id=?", s.Tenant, s.ID).Scan(&state.Version, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &state.Messages)
	}
	return state, err
}
func (d *database) Save(ctx context.Context, s agent.Session, version uint64, m []gateway.Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var res sql.Result
	if version == 0 {
		res, err = d.ExecContext(ctx, "INSERT INTO sessions VALUES(?,?,1,?) ON CONFLICT DO NOTHING", s.Tenant, s.ID, b)
	} else {
		res, err = d.ExecContext(ctx, "UPDATE sessions SET version=version+1,messages=? WHERE tenant=? AND id=? AND version=?", b, s.Tenant, s.ID, version)
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return agent.ErrConflict
	}
	return err
}
func (d *database) observe(o gateway.Observation) {
	status := "ok"
	if o.Err != nil {
		status = "error"
		if errors.Is(o.Err, gateway.ErrLimit) {
			status = "limited"
		}
	}
	_, err := d.Exec("INSERT INTO calls(ts,request,tenant,agent,model,input,output,cost,latency,cached,status) VALUES(?,?,?,?,?,?,?,?,?,?,?)", time.Now().Unix(), o.RequestID, o.TenantID, o.AgentID, o.Model, o.Usage.Input, o.Usage.Output, o.EstimatedUSD, o.Duration.Milliseconds(), o.CacheHit, status)
	if err != nil {
		slog.Error("record model call", "error", err)
	}
}
func (d *database) lookupKey(hash [32]byte) (string, error) {
	var tenant string
	err := d.QueryRow("SELECT tenant FROM virtual_keys WHERE digest=?", hash[:]).Scan(&tenant)
	return tenant, err
}
func randomToken() (string, error) {
	var b [32]byte
	_, err := rand.Read(b[:])
	return hex.EncodeToString(b[:]), err
}
func localSecret(path string) (string, error) {
	value, err := os.ReadFile(path)
	if err == nil {
		return string(value), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	if _, err = f.WriteString(token); err != nil {
		f.Close()
		return "", err
	}
	return token, f.Close()
}
