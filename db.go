package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

type Topic struct {
	ID        int64     `json:"id"`
	Unit      string    `json:"unit"`
	Category  string    `json:"category"`
	PartType  string    `json:"part_type"`
	TitleEN   string    `json:"title_en"`
	TitleRU   string    `json:"title_ru"`
	Bullets   []string  `json:"bullets"`
	Vocab     []string  `json:"vocab"`
	SortOrder int       `json:"sort_order"`
	IsActive  bool      `json:"is_active"`
	IsDrawn   bool      `json:"is_drawn"`
	CreatedAt time.Time `json:"created_at"`
}

type DeckSettings struct {
	DrawMode     string `json:"draw_mode"`
	PrepSeconds  int    `json:"prep_seconds"`
	SpeakSeconds int    `json:"speak_seconds"`
	LastCategory string `json:"last_category"`
	LastUnit     string `json:"last_unit"`
	LastTopicID  int64  `json:"last_topic_id"`
}

type Store struct {
	db     *sql.DB
	driver string // "pgx" | "sqlite"
}

func InitStore() (*Store, error) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	driver := "sqlite"
	if dsn != "" {
		driver = "pgx"
	} else {
		dsn = "speaking_deck.db"
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open db (%s): %w", driver, err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping db (%s): %w", driver, err)
	}

	s := &Store{db: db, driver: driver}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) rebind(q string) string {
	if s.driver != "sqlite" {
		return q
	}
	var out strings.Builder
	for i := 0; i < len(q); i++ {
		if q[i] == '$' && i+1 < len(q) && q[i+1] >= '0' && q[i+1] <= '9' {
			for i+1 < len(q) && q[i+1] >= '0' && q[i+1] <= '9' {
				i++
			}
			out.WriteByte('?')
		} else {
			out.WriteByte(q[i])
		}
	}
	return out.String()
}

func (s *Store) migrate() error {
	idCol := "SERIAL PRIMARY KEY"
	if s.driver == "sqlite" {
		idCol = "INTEGER PRIMARY KEY AUTOINCREMENT"
	}

	topicsSQL := fmt.Sprintf(`
	CREATE TABLE IF NOT EXISTS topics (
		id %s,
		unit TEXT NOT NULL DEFAULT 'General',
		category TEXT NOT NULL DEFAULT 'General',
		part_type TEXT NOT NULL DEFAULT 'Part 3',
		title_en TEXT NOT NULL,
		title_ru TEXT NOT NULL DEFAULT '',
		bullets_json TEXT NOT NULL DEFAULT '[]',
		vocab_json TEXT NOT NULL DEFAULT '[]',
		sort_order INTEGER NOT NULL DEFAULT 0,
		is_active BOOLEAN NOT NULL DEFAULT TRUE,
		is_drawn BOOLEAN NOT NULL DEFAULT FALSE,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);`, idCol)

	settingsSQL := `
	CREATE TABLE IF NOT EXISTS deck_settings (
		id INTEGER PRIMARY KEY,
		draw_mode TEXT NOT NULL DEFAULT 'no_same_category',
		prep_seconds INTEGER NOT NULL DEFAULT 0,
		speak_seconds INTEGER NOT NULL DEFAULT 120,
		last_category TEXT NOT NULL DEFAULT '',
		last_unit TEXT NOT NULL DEFAULT '',
		last_topic_id INTEGER NOT NULL DEFAULT 0
	);`

	if _, err := s.db.Exec(topicsSQL); err != nil {
		return fmt.Errorf("migrate topics: %w", err)
	}
	if _, err := s.db.Exec(settingsSQL); err != nil {
		return fmt.Errorf("migrate settings: %w", err)
	}

	_, err := s.db.Exec(`
		INSERT INTO deck_settings (id, draw_mode, prep_seconds, speak_seconds, last_category, last_unit, last_topic_id)
		SELECT 1, 'no_same_category', 0, 120, '', '', 0
		WHERE NOT EXISTS (SELECT 1 FROM deck_settings WHERE id = 1);
	`)
	return err
}

func (s *Store) GetSettings() (DeckSettings, error) {
	var cfg DeckSettings
	err := s.db.QueryRow(`
		SELECT draw_mode, prep_seconds, speak_seconds, last_category, last_unit, last_topic_id
		FROM deck_settings WHERE id = 1
	`).Scan(&cfg.DrawMode, &cfg.PrepSeconds, &cfg.SpeakSeconds, &cfg.LastCategory, &cfg.LastUnit, &cfg.LastTopicID)
	return cfg, err
}

func (s *Store) UpdateSettings(cfg DeckSettings) error {
	_, err := s.db.Exec(s.rebind(`
		UPDATE deck_settings
		SET draw_mode = $1, prep_seconds = $2, speak_seconds = $3,
		    last_category = $4, last_unit = $5, last_topic_id = $6
		WHERE id = 1
	`), cfg.DrawMode, cfg.PrepSeconds, cfg.SpeakSeconds, cfg.LastCategory, cfg.LastUnit, cfg.LastTopicID)
	return err
}

func (s *Store) ListTopics() ([]Topic, error) {
	rows, err := s.db.Query(`
		SELECT id, unit, category, part_type, title_en, title_ru,
		       bullets_json, vocab_json, sort_order, is_active, is_drawn, created_at
		FROM topics
		ORDER BY sort_order ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Topic
	for rows.Next() {
		var t Topic
		var bulletsRaw, vocabRaw string
		if err := rows.Scan(
			&t.ID, &t.Unit, &t.Category, &t.PartType, &t.TitleEN, &t.TitleRU,
			&bulletsRaw, &vocabRaw, &t.SortOrder, &t.IsActive, &t.IsDrawn, &t.CreatedAt,
		); err != nil {
			return nil, err
		}

		_ = json.Unmarshal([]byte(bulletsRaw), &t.Bullets)
		_ = json.Unmarshal([]byte(vocabRaw), &t.Vocab)
		if t.Bullets == nil {
			t.Bullets = []string{}
		}
		if t.Vocab == nil {
			t.Vocab = []string{}
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if list == nil {
		list = []Topic{}
	}
	return list, nil
}

func (s *Store) CreateTopic(t Topic) (Topic, error) {
	if t.Bullets == nil {
		t.Bullets = []string{}
	}
	if t.Vocab == nil {
		t.Vocab = []string{}
	}
	bulletsRaw, _ := json.Marshal(t.Bullets)
	vocabRaw, _ := json.Marshal(t.Vocab)

	if t.SortOrder == 0 {
		var maxOrder sql.NullInt64
		_ = s.db.QueryRow(`SELECT MAX(sort_order) FROM topics`).Scan(&maxOrder)
		t.SortOrder = int(maxOrder.Int64) + 1
	}

	if s.driver == "pgx" {
		err := s.db.QueryRow(`
			INSERT INTO topics (unit, category, part_type, title_en, title_ru, bullets_json, vocab_json, sort_order, is_active, is_drawn)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, FALSE)
			RETURNING id, created_at
		`, t.Unit, t.Category, t.PartType, t.TitleEN, t.TitleRU, string(bulletsRaw), string(vocabRaw), t.SortOrder, t.IsActive).
			Scan(&t.ID, &t.CreatedAt)
		return t, err
	}

	res, err := s.db.Exec(`
		INSERT INTO topics (unit, category, part_type, title_en, title_ru, bullets_json, vocab_json, sort_order, is_active, is_drawn)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	`, t.Unit, t.Category, t.PartType, t.TitleEN, t.TitleRU, string(bulletsRaw), string(vocabRaw), t.SortOrder, t.IsActive)
	if err != nil {
		return t, err
	}
	t.ID, _ = res.LastInsertId()
	t.CreatedAt = time.Now()
	return t, nil
}

func (s *Store) UpdateTopic(t Topic) error {
	if t.Bullets == nil {
		t.Bullets = []string{}
	}
	if t.Vocab == nil {
		t.Vocab = []string{}
	}
	bulletsRaw, _ := json.Marshal(t.Bullets)
	vocabRaw, _ := json.Marshal(t.Vocab)
	_, err := s.db.Exec(s.rebind(`
		UPDATE topics
		SET unit = $1, category = $2, part_type = $3, title_en = $4, title_ru = $5,
		    bullets_json = $6, vocab_json = $7, sort_order = $8, is_active = $9, is_drawn = $10
		WHERE id = $11
	`), t.Unit, t.Category, t.PartType, t.TitleEN, t.TitleRU, string(bulletsRaw), string(vocabRaw), t.SortOrder, t.IsActive, t.IsDrawn, t.ID)
	return err
}

func (s *Store) DeleteTopic(id int64) error {
	_, err := s.db.Exec(s.rebind(`DELETE FROM topics WHERE id = $1`), id)
	return err
}

func (s *Store) ResetDrawn() error {
	if _, err := s.db.Exec(`UPDATE topics SET is_drawn = FALSE`); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE deck_settings SET last_category = '', last_unit = '', last_topic_id = 0 WHERE id = 1`)
	return err
}

func (s *Store) SetTopicDrawn(id int64, drawn bool) error {
	_, err := s.db.Exec(s.rebind(`UPDATE topics SET is_drawn = $1 WHERE id = $2`), drawn, id)
	return err
}

func (s *Store) SetUnitActive(unit string, active bool) error {
	_, err := s.db.Exec(s.rebind(`UPDATE topics SET is_active = $1 WHERE unit = $2`), active, unit)
	return err
}
func (s *Store) DeleteAllTopics() error {
	if _, err := s.db.Exec(`DELETE FROM topics`); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE deck_settings SET last_category = '', last_unit = '', last_topic_id = 0 WHERE id = 1`)
	return err
}
