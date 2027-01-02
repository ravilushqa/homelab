package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

type Plan struct {
	Goal      string   `json:"goal"`
	Opening   string   `json:"opening"`
	Steps     []string `json:"steps"`
	Questions []string `json:"questions"`
}

type Summary struct {
	Outcome       string   `json:"outcome"`
	Done          string   `json:"done"`
	Answers       []string `json:"answers"`
	Agreements    []string `json:"agreements"`
	Deadlines     []string `json:"deadlines"`
	NextActions   []string `json:"next_actions"`
	OpenQuestions []string `json:"open_questions"`
}

type Call struct {
	ID           string    `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	Mode         string    `json:"mode"` // phone | sim
	Number       string    `json:"number"`
	Contact      string    `json:"contact"`
	Task         string    `json:"task"`
	Language     string    `json:"language"`
	Instructions string    `json:"instructions"`
	Status       string    `json:"status"`
	Result       string    `json:"result"`
	Consent      string    `json:"consent"` // "", granted, refused
	Duration     int       `json:"duration_seconds"`
	CostUSD      float64   `json:"cost_usd"`
	Error        string    `json:"error"`
	Plan         Plan      `json:"plan"`
	Summary      *Summary  `json:"summary,omitempty"`
}

type Line struct {
	At      time.Time `json:"at"`
	Speaker string    `json:"speaker"` // agent | callee | owner | system
	Text    string    `json:"text"`
}

type Contact struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Number string `json:"number"`
}

var ErrNotFound = errors.New("not found")

type Store struct{ db *sql.DB }

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS calls (id TEXT PRIMARY KEY, created_at INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS lines (call_id TEXT NOT NULL REFERENCES calls(id) ON DELETE CASCADE, at INTEGER NOT NULL, speaker TEXT NOT NULL, text TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS lines_call ON lines(call_id);
CREATE TABLE IF NOT EXISTS contacts (id INTEGER PRIMARY KEY, name TEXT NOT NULL, number TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
-- Limits must survive deletion of a call, so spend and dial attempts are kept apart without personal data.
CREATE TABLE IF NOT EXISTS ledger (at INTEGER NOT NULL, dials INTEGER NOT NULL, cost_usd REAL NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Save(c *Call) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO calls(id, created_at, data) VALUES(?,?,?)
ON CONFLICT(id) DO UPDATE SET data = excluded.data`, c.ID, c.CreatedAt.Unix(), string(data))
	return err
}

func (s *Store) Get(id string) (*Call, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM calls WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c := &Call{}
	return c, json.Unmarshal([]byte(data), c)
}

func (s *Store) List() ([]*Call, error) {
	rows, err := s.db.Query(`SELECT data FROM calls ORDER BY created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Call{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		c := &Call{}
		if err := json.Unmarshal([]byte(data), c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) Delete(id string) error {
	res, err := s.db.Exec(`DELETE FROM calls WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) AddLine(id string, l Line) error {
	_, err := s.db.Exec(`INSERT INTO lines(call_id, at, speaker, text) VALUES(?,?,?,?)`, id, l.At.UnixMilli(), l.Speaker, l.Text)
	return err
}

func (s *Store) Lines(id string) ([]Line, error) {
	rows, err := s.db.Query(`SELECT at, speaker, text FROM lines WHERE call_id = ? ORDER BY rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Line{}
	for rows.Next() {
		var l Line
		var at int64
		if err := rows.Scan(&at, &l.Speaker, &l.Text); err != nil {
			return nil, err
		}
		l.At = time.UnixMilli(at).UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) Record(at time.Time, dials int, cost float64) error {
	_, err := s.db.Exec(`INSERT INTO ledger(at, dials, cost_usd) VALUES(?,?,?)`, at.Unix(), dials, cost)
	return err
}

func (s *Store) Usage(since time.Time) (dials int, cost float64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(SUM(dials),0), COALESCE(SUM(cost_usd),0) FROM ledger WHERE at >= ?`, since.Unix()).Scan(&dials, &cost)
	return dials, cost, err
}

// Purge deletes calls older than the retention period.
func (s *Store) Purge(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM calls WHERE created_at < ?`, before.Unix())
	return err
}

func (s *Store) RetentionDays() int {
	days := 90
	var v string
	if s.db.QueryRow(`SELECT value FROM settings WHERE key = 'retention_days'`).Scan(&v) == nil {
		_ = json.Unmarshal([]byte(v), &days)
	}
	return days
}

func (s *Store) SetRetentionDays(days int) error {
	v, _ := json.Marshal(days)
	_, err := s.db.Exec(`INSERT INTO settings(key, value) VALUES('retention_days', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(v))
	return err
}

func (s *Store) Contacts() ([]Contact, error) {
	rows, err := s.db.Query(`SELECT id, name, number FROM contacts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Contact{}
	for rows.Next() {
		var c Contact
		if err := rows.Scan(&c.ID, &c.Name, &c.Number); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) AddContact(name, number string) error {
	_, err := s.db.Exec(`INSERT INTO contacts(name, number) VALUES(?,?)`, name, number)
	return err
}

func (s *Store) DeleteContact(id int64) error {
	_, err := s.db.Exec(`DELETE FROM contacts WHERE id = ?`, id)
	return err
}
