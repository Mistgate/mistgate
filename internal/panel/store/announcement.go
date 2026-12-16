package store

import (
	"context"
	"database/sql"
	"errors"
)

// Announcement is one announcement of the user page (migration 00179). Titles and Texts are by language code; the panel checks them on
// write, so a row that cannot be read back (a hand edit) reads as having no text rather than failing the list.
type Announcement struct {
	ID                       string
	DateUnix                 int64
	Tag                      string
	Pinned                   bool
	EndsUnix                 int64 // 0 = no end
	Titles, Texts            map[string]string
	CreatedUnix, UpdatedUnix int64
}

const announcementColumns = `id, date_unix, tag, pinned, ends_unix, titles_json, texts_json, created_unix, updated_unix`

// Announcements lists every announcement, pinned first, then the newest date first (the order the page shows them in).
func (s *Store) Announcements(ctx context.Context) ([]Announcement, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+announcementColumns+` FROM announcement ORDER BY pinned DESC, date_unix DESC, created_unix DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Announcement
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Announcement reads one by id; ErrNotFound when there is none.
func (s *Store) Announcement(ctx context.Context, id string) (Announcement, error) {
	a, err := scanAnnouncement(s.R.QueryRowContext(ctx, `SELECT `+announcementColumns+` FROM announcement WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Announcement{}, ErrNotFound
	}
	return a, err
}

// AddAnnouncement stores a new announcement (its id is the caller's).
func (s *Store) AddAnnouncement(ctx context.Context, a Announcement) error {
	titles, texts := jsonMap(a.Titles), jsonMap(a.Texts)
	_, err := s.W.ExecContext(ctx, `INSERT INTO announcement (`+announcementColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.DateUnix, a.Tag, boolInt(a.Pinned), a.EndsUnix, titles, texts, a.CreatedUnix, a.UpdatedUnix)
	return err
}

// UpdateAnnouncement replaces everything but the id and the creation time; ErrNotFound when there is no such announcement.
func (s *Store) UpdateAnnouncement(ctx context.Context, a Announcement) error {
	res, err := s.W.ExecContext(ctx, `UPDATE announcement SET date_unix = ?, tag = ?, pinned = ?, ends_unix = ?, titles_json = ?, texts_json = ?, updated_unix = ? WHERE id = ?`,
		a.DateUnix, a.Tag, boolInt(a.Pinned), a.EndsUnix, jsonMap(a.Titles), jsonMap(a.Texts), a.UpdatedUnix, a.ID)
	return affected(res, err)
}

// DeleteAnnouncement removes one; ErrNotFound when there is no such announcement.
func (s *Store) DeleteAnnouncement(ctx context.Context, id string) error {
	return affected(s.W.ExecContext(ctx, `DELETE FROM announcement WHERE id = ?`, id))
}

// CountAnnouncements is how many there are.
func (s *Store) CountAnnouncements(ctx context.Context) (n int, err error) {
	err = s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM announcement`).Scan(&n)
	return n, err
}

// affected maps a write that touched no row to ErrNotFound.
func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}
func scanAnnouncement(r interface{ Scan(...any) error }) (Announcement, error) {
	var a Announcement
	var pinned int64
	var titles, texts string
	if err := r.Scan(&a.ID, &a.DateUnix, &a.Tag, &pinned, &a.EndsUnix, &titles, &texts, &a.CreatedUnix, &a.UpdatedUnix); err != nil {
		return Announcement{}, err
	}
	a.Pinned = pinned != 0
	a.Titles, a.Texts = parseMap(titles), parseMap(texts)
	return a, nil
}
