// Package content manages site announcements, audiences and scheduled visibility.
package content

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/extensions"
)

var (
	ErrInvalidAnnouncement  = access.Problem{Status: 400, Code: "invalid_announcement"}
	ErrInvalidFilter        = access.Problem{Status: 400, Code: "invalid_filter"}
	ErrForbidden            = access.Problem{Status: 403, Code: "forbidden"}
	ErrAnnouncementNotFound = access.Problem{Status: 404, Code: "not_found"}
	ErrAnnouncementConflict = access.Problem{Status: 409, Code: "announcement_conflict"}
)

const (
	AudiencePublic        = "public"
	AudienceAuthenticated = "authenticated"
)

var validAudiences = map[string]bool{
	AudiencePublic:        true,
	AudienceAuthenticated: true,
}

var validStates = map[string]bool{
	"draft": true, "scheduled": true, "published": true, "withdrawn": true, "expired": true,
}

type Store struct {
	DB *sql.DB
}

type Announcement struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Audience    string `json:"audience"`
	State       string `json:"state"`
	Pinned      bool   `json:"pinned"`
	PublishAt   string `json:"publishAt,omitempty"`
	ExpireAt    string `json:"expireAt,omitempty"`
	WithdrawnAt string `json:"withdrawnAt,omitempty"`
	AuthorID    string `json:"authorId,omitempty"`
	AuthorName  string `json:"authorName,omitempty"`
	Version     int64  `json:"version"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

type SaveInput struct {
	ID        string `json:"id"`
	Version   int64  `json:"version"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Audience  string `json:"audience"`
	Pinned    bool   `json:"pinned"`
	PublishAt string `json:"publishAt"`
	ExpireAt  string `json:"expireAt"`
	Action    string `json:"action"` // draft | publish | schedule
}

type ActionInput struct {
	ID        string `json:"id"`
	Version   int64  `json:"version"`
	PublishAt string `json:"publishAt,omitempty"`
	ExpireAt  string `json:"expireAt,omitempty"`
}

type AdminFilter struct {
	State     string
	Audience  string
	Query     string
	Sort      string // updated_at | publish_at | created_at
	Direction string // asc | desc
	Offset    int
}

func cleanText(s string, minRunes, maxRunes int) (string, bool) {
	if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
		return "", false
	}
	trimmed := strings.TrimSpace(s)
	n := utf8.RuneCountInString(trimmed)
	if n < minRunes || n > maxRunes {
		return "", false
	}
	return trimmed, true
}

func parseOptionalTime(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, ErrInvalidAnnouncement
	}
	u := t.UTC()
	return &u, nil
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return "%" + s + "%"
}

func resolveEffectiveState(state string, publishAt, expireAt sql.NullTime, now time.Time) string {
	if state == "withdrawn" || state == "draft" {
		return state
	}
	if expireAt.Valid && !expireAt.Time.After(now) {
		return "expired"
	}
	if state == "scheduled" && publishAt.Valid && !publishAt.Time.After(now) {
		return "published"
	}
	return state
}

// ListVisible returns currently active announcements filtered by audience and
// live time window, ordered pinned-first then newest publish_at first.
// Unauthenticated visitors only see audience='public'.
func (s Store) ListVisible(ctx context.Context, now time.Time, authenticated bool) ([]Announcement, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id::text,title,body,audience,pinned,publish_at,expire_at,version,created_at,updated_at
 FROM announcements
 WHERE state IN ('scheduled','published')
   AND publish_at <= $1
   AND (expire_at IS NULL OR expire_at > $1)
   AND ($2 = true OR audience = 'public')
 ORDER BY pinned DESC, publish_at DESC, id DESC
 LIMIT 50`, now, authenticated)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		var a Announcement
		var pubAt, expAt sql.NullTime
		var created, updated time.Time
		if err := rows.Scan(&a.ID, &a.Title, &a.Body, &a.Audience, &a.Pinned, &pubAt, &expAt, &a.Version, &created, &updated); err != nil {
			return nil, err
		}
		a.State = "published"
		if pubAt.Valid {
			a.PublishAt = pubAt.Time.UTC().Format(time.RFC3339)
		}
		if expAt.Valid {
			a.ExpireAt = expAt.Time.UTC().Format(time.RFC3339)
		}
		a.CreatedAt = created.UTC().Format(time.RFC3339)
		a.UpdatedAt = updated.UTC().Format(time.RFC3339)
		out = append(out, a)
	}
	return out, rows.Err()
}

// SyncSchedule transitions due scheduled announcements to published (emitting
// announcement.published events) and expires overdue announcements.
func (s Store) SyncSchedule(ctx context.Context, now time.Time) (int, int, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	// 1. Expire any overdue scheduled or published announcements first.
	expRes, err := tx.ExecContext(ctx, `UPDATE announcements
 SET state='expired',version=version+1,updated_at=$1
 WHERE state IN ('scheduled','published') AND expire_at IS NOT NULL AND expire_at <= $1`, now)
	if err != nil {
		return 0, 0, err
	}
	expN, _ := expRes.RowsAffected()

	// 2. Promote due scheduled announcements to published and emit plugin events.
	rows, err := tx.QueryContext(ctx, `UPDATE announcements
 SET state='published',version=version+1,updated_at=$1
 WHERE state='scheduled' AND publish_at <= $1 AND (expire_at IS NULL OR expire_at > $1)
 RETURNING id::text,title,audience,pinned,publish_at,version`, now)
	if err != nil {
		return 0, 0, err
	}
	type pubRow struct {
		id, title, audience string
		pinned              bool
		publishAt           time.Time
		version             int64
	}
	var promoted []pubRow
	for rows.Next() {
		var r pubRow
		if err := rows.Scan(&r.id, &r.title, &r.audience, &r.pinned, &r.publishAt, &r.version); err != nil {
			rows.Close()
			return 0, 0, err
		}
		promoted = append(promoted, r)
	}
	if err := rows.Close(); err != nil {
		return 0, 0, err
	}
	for _, r := range promoted {
		_, _ = extensions.EmitEvent(ctx, tx, "announcement.published", r.id, r.version, "", map[string]any{
			"announcementId": r.id,
			"title":          r.title,
			"audience":       r.audience,
			"pinned":         r.pinned,
			"publishAt":      r.publishAt.UTC().Format(time.RFC3339),
		})
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	return len(promoted), int(expN), nil
}

func (s Store) ListAdmin(ctx context.Context, actor access.Account, f AdminFilter, now time.Time) ([]Announcement, error) {
	if !actor.Has("content.manage") {
		return nil, ErrForbidden
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if err := validateAdminFilter(f); err != nil {
		return nil, err
	}
	conds := []string{"true"}
	args := []any{}
	if f.State != "" {
		switch f.State {
		case "published":
			args = append(args, now)
			p := len(args)
			conds = append(conds, fmt.Sprintf("(a.state IN ('scheduled','published') AND a.publish_at <= $%d AND (a.expire_at IS NULL OR a.expire_at > $%d))", p, p))
		case "scheduled":
			args = append(args, now)
			p := len(args)
			conds = append(conds, fmt.Sprintf("(a.state='scheduled' AND a.publish_at > $%d AND (a.expire_at IS NULL OR a.expire_at > $%d))", p, p))
		case "expired":
			args = append(args, now)
			p := len(args)
			conds = append(conds, fmt.Sprintf("(a.state='expired' OR (a.state IN ('scheduled','published') AND a.expire_at IS NOT NULL AND a.expire_at <= $%d))", p))
		default:
			args = append(args, f.State)
			conds = append(conds, fmt.Sprintf("a.state=$%d", len(args)))
		}
	}
	if f.Audience != "" {
		args = append(args, f.Audience)
		conds = append(conds, fmt.Sprintf("a.audience=$%d", len(args)))
	}
	if f.Query != "" {
		args = append(args, escapeLike(f.Query))
		conds = append(conds, fmt.Sprintf("(a.title ILIKE $%d ESCAPE '\\' OR a.body ILIKE $%d ESCAPE '\\')", len(args), len(args)))
	}
	orderBy := adminSortClause(f.Sort, f.Direction)
	args = append(args, f.Offset)
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id::text,a.title,a.body,a.audience,a.state,a.pinned,
 a.publish_at,a.expire_at,a.withdrawn_at,a.author_id::text,coalesce(nullif(u.display_name,''),u.email_norm),
 a.version,a.created_at,a.updated_at
 FROM announcements a
 JOIN users u ON u.id=a.author_id
 WHERE `+strings.Join(conds, " AND ")+`
 ORDER BY `+orderBy+` LIMIT 50 OFFSET `+fmt.Sprintf("$%d", len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		var a Announcement
		var pubAt, expAt, wdAt sql.NullTime
		var created, updated time.Time
		if err := rows.Scan(&a.ID, &a.Title, &a.Body, &a.Audience, &a.State, &a.Pinned,
			&pubAt, &expAt, &wdAt, &a.AuthorID, &a.AuthorName, &a.Version, &created, &updated); err != nil {
			return nil, err
		}
		a.State = resolveEffectiveState(a.State, pubAt, expAt, now)
		if pubAt.Valid {
			a.PublishAt = pubAt.Time.UTC().Format(time.RFC3339)
		}
		if expAt.Valid {
			a.ExpireAt = expAt.Time.UTC().Format(time.RFC3339)
		}
		if wdAt.Valid {
			a.WithdrawnAt = wdAt.Time.UTC().Format(time.RFC3339)
		}
		a.CreatedAt = created.UTC().Format(time.RFC3339)
		a.UpdatedAt = updated.UTC().Format(time.RFC3339)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s Store) Save(ctx context.Context, actor access.Account, in SaveInput, now time.Time, reqID string) (Announcement, error) {
	if !actor.Has("content.manage") {
		return Announcement{}, ErrForbidden
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	title, ok := cleanText(in.Title, 1, 160)
	if !ok {
		return Announcement{}, ErrInvalidAnnouncement
	}
	body, ok := cleanText(in.Body, 1, 16000)
	if !ok {
		return Announcement{}, ErrInvalidAnnouncement
	}
	audience := strings.TrimSpace(in.Audience)
	if !validAudiences[audience] {
		return Announcement{}, ErrInvalidAnnouncement
	}
	action := strings.TrimSpace(in.Action)
	if action == "" {
		action = "draft"
	}
	if action != "draft" && action != "publish" && action != "schedule" {
		return Announcement{}, ErrInvalidAnnouncement
	}
	pubAt, err := parseOptionalTime(in.PublishAt)
	if err != nil {
		return Announcement{}, err
	}
	expAt, err := parseOptionalTime(in.ExpireAt)
	if err != nil {
		return Announcement{}, err
	}

	var state string
	switch action {
	case "draft":
		state = "draft"
		if expAt != nil {
			if pubAt == nil || !expAt.After(*pubAt) {
				return Announcement{}, ErrInvalidAnnouncement
			}
		}
	case "publish":
		if pubAt == nil || pubAt.After(now) {
			t := now
			pubAt = &t
		}
		if expAt != nil && (!expAt.After(*pubAt) || !expAt.After(now)) {
			return Announcement{}, ErrInvalidAnnouncement
		}
		state = "published"
	case "schedule":
		if pubAt == nil {
			return Announcement{}, ErrInvalidAnnouncement
		}
		if expAt != nil && (!expAt.After(*pubAt) || !expAt.After(now)) {
			return Announcement{}, ErrInvalidAnnouncement
		}
		if pubAt.After(now) {
			state = "scheduled"
		} else {
			state = "published"
		}
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Announcement{}, err
	}
	defer tx.Rollback()

	var id string
	var version int64
	auditAction := "announcement.save"
	if action == "publish" {
		auditAction = "announcement.publish"
	} else if action == "schedule" {
		auditAction = "announcement.schedule"
	}

	if strings.TrimSpace(in.ID) == "" {
		err = tx.QueryRowContext(ctx, `INSERT INTO announcements(title,body,audience,state,pinned,publish_at,expire_at,author_id,updated_by)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$8)
 RETURNING id::text,version`,
			title, body, audience, state, in.Pinned, pubAt, expAt, actor.ID).Scan(&id, &version)
		if err != nil {
			return Announcement{}, err
		}
	} else {
		if !catalog.ValidID(in.ID) || in.Version < 1 {
			return Announcement{}, ErrInvalidAnnouncement
		}
		id = in.ID
		err = tx.QueryRowContext(ctx, `UPDATE announcements
 SET title=$2,body=$3,audience=$4,state=$5,pinned=$6,publish_at=$7,expire_at=$8,
     withdrawn_at=NULL,updated_by=$9,version=version+1,updated_at=$10
 WHERE id=$1 AND version=$11
 RETURNING version`,
			id, title, body, audience, state, in.Pinned, pubAt, expAt, actor.ID, now, in.Version).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			var exists bool
			_ = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM announcements WHERE id=$1)`, id).Scan(&exists)
			if !exists {
				return Announcement{}, ErrAnnouncementNotFound
			}
			return Announcement{}, ErrAnnouncementConflict
		}
		if err != nil {
			return Announcement{}, err
		}
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,$2,$3,'success',$4)`, actor.ID, auditAction, id, reqID); err != nil {
		return Announcement{}, err
	}
	if state == "published" && pubAt != nil {
		_, _ = extensions.EmitEvent(ctx, tx, "announcement.published", id, version, reqID, map[string]any{
			"announcementId": id,
			"title":          title,
			"audience":       audience,
			"pinned":         in.Pinned,
			"publishAt":      pubAt.UTC().Format(time.RFC3339),
		})
	}
	if err = tx.Commit(); err != nil {
		return Announcement{}, err
	}
	return s.getAdminByID(ctx, id, now)
}

func (s Store) Withdraw(ctx context.Context, actor access.Account, in ActionInput, now time.Time, reqID string) (Announcement, error) {
	if !actor.Has("content.manage") {
		return Announcement{}, ErrForbidden
	}
	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return Announcement{}, ErrInvalidAnnouncement
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Announcement{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE announcements
 SET state='withdrawn',withdrawn_at=$2,updated_by=$3,version=version+1,updated_at=$2
 WHERE id=$1 AND version=$4 AND state<>'withdrawn'`, in.ID, now, actor.ID, in.Version)
	if err != nil {
		return Announcement{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		var exists bool
		_ = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM announcements WHERE id=$1)`, in.ID).Scan(&exists)
		if !exists {
			return Announcement{}, ErrAnnouncementNotFound
		}
		return Announcement{}, ErrAnnouncementConflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'announcement.withdraw',$2,'success',$3)`, actor.ID, in.ID, reqID); err != nil {
		return Announcement{}, err
	}
	if err = tx.Commit(); err != nil {
		return Announcement{}, err
	}
	return s.getAdminByID(ctx, in.ID, now)
}

func (s Store) Publish(ctx context.Context, actor access.Account, in ActionInput, now time.Time, reqID string) (Announcement, error) {
	if !actor.Has("content.manage") {
		return Announcement{}, ErrForbidden
	}
	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return Announcement{}, ErrInvalidAnnouncement
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Announcement{}, err
	}
	defer tx.Rollback()

	var title, audience string
	var pinned bool
	var curPub, curExp sql.NullTime
	var version int64
	err = tx.QueryRowContext(ctx, `SELECT title,audience,pinned,publish_at,expire_at,version
 FROM announcements WHERE id=$1 FOR UPDATE`, in.ID).Scan(&title, &audience, &pinned, &curPub, &curExp, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return Announcement{}, ErrAnnouncementNotFound
	}
	if err != nil {
		return Announcement{}, err
	}
	if version != in.Version {
		return Announcement{}, ErrAnnouncementConflict
	}

	pubAt, err := parseOptionalTime(in.PublishAt)
	if err != nil {
		return Announcement{}, err
	}
	expAt, err := parseOptionalTime(in.ExpireAt)
	if err != nil {
		return Announcement{}, err
	}
	if expAt == nil && curExp.Valid {
		t := curExp.Time.UTC()
		expAt = &t
	}
	if pubAt == nil {
		t := now
		pubAt = &t
	}
	if expAt != nil && (!expAt.After(*pubAt) || !expAt.After(now)) {
		return Announcement{}, ErrInvalidAnnouncement
	}

	state := "published"
	auditAction := "announcement.publish"
	if pubAt.After(now) {
		state = "scheduled"
		auditAction = "announcement.schedule"
	}
	nextVersion := version + 1
	if _, err = tx.ExecContext(ctx, `UPDATE announcements
 SET state=$2,publish_at=$3,expire_at=$4,withdrawn_at=NULL,updated_by=$5,version=$6,updated_at=$7
 WHERE id=$1`, in.ID, state, pubAt, expAt, actor.ID, nextVersion, now); err != nil {
		return Announcement{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,$2,$3,'success',$4)`, actor.ID, auditAction, in.ID, reqID); err != nil {
		return Announcement{}, err
	}
	if state == "published" {
		_, _ = extensions.EmitEvent(ctx, tx, "announcement.published", in.ID, nextVersion, reqID, map[string]any{
			"announcementId": in.ID,
			"title":          title,
			"audience":       audience,
			"pinned":         pinned,
			"publishAt":      pubAt.UTC().Format(time.RFC3339),
		})
	}
	if err = tx.Commit(); err != nil {
		return Announcement{}, err
	}
	return s.getAdminByID(ctx, in.ID, now)
}

func (s Store) getAdminByID(ctx context.Context, id string, now time.Time) (Announcement, error) {
	var a Announcement
	var pubAt, expAt, wdAt sql.NullTime
	var created, updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT a.id::text,a.title,a.body,a.audience,a.state,a.pinned,
 a.publish_at,a.expire_at,a.withdrawn_at,a.author_id::text,coalesce(nullif(u.display_name,''),u.email_norm),
 a.version,a.created_at,a.updated_at
 FROM announcements a
 JOIN users u ON u.id=a.author_id
 WHERE a.id=$1`, id).Scan(&a.ID, &a.Title, &a.Body, &a.Audience, &a.State, &a.Pinned,
		&pubAt, &expAt, &wdAt, &a.AuthorID, &a.AuthorName, &a.Version, &created, &updated)
	if err != nil {
		return Announcement{}, err
	}
	a.State = resolveEffectiveState(a.State, pubAt, expAt, now)
	if pubAt.Valid {
		a.PublishAt = pubAt.Time.UTC().Format(time.RFC3339)
	}
	if expAt.Valid {
		a.ExpireAt = expAt.Time.UTC().Format(time.RFC3339)
	}
	if wdAt.Valid {
		a.WithdrawnAt = wdAt.Time.UTC().Format(time.RFC3339)
	}
	a.CreatedAt = created.UTC().Format(time.RFC3339)
	a.UpdatedAt = updated.UTC().Format(time.RFC3339)
	return a, nil
}

func validateAdminFilter(f AdminFilter) error {
	if f.State != "" && !validStates[f.State] {
		return ErrInvalidFilter
	}
	if f.Audience != "" && !validAudiences[f.Audience] {
		return ErrInvalidFilter
	}
	if len(f.Query) > 100 || strings.ContainsRune(f.Query, 0) {
		return ErrInvalidFilter
	}
	if f.Direction != "" && f.Direction != "asc" && f.Direction != "desc" {
		return ErrInvalidFilter
	}
	switch f.Sort {
	case "", "updated_at", "publish_at", "created_at":
	default:
		return ErrInvalidFilter
	}
	if f.Offset < 0 || f.Offset > 1000000 {
		return ErrInvalidFilter
	}
	return nil
}

func adminSortClause(sortKey, direction string) string {
	dir := "DESC"
	if direction == "asc" {
		dir = "ASC"
	}
	switch sortKey {
	case "publish_at":
		return "a.pinned DESC, coalesce(a.publish_at, a.created_at) " + dir + ", a.id " + dir
	case "created_at":
		return "a.created_at " + dir + ", a.id " + dir
	default:
		return "a.pinned DESC, a.updated_at " + dir + ", a.id " + dir
	}
}
