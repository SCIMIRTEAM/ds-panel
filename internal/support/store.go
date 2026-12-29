package support

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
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
	ErrInvalidTicket   = access.Problem{Status: 400, Code: "invalid_ticket"}
	ErrInvalidFilter   = access.Problem{Status: 400, Code: "invalid_filter"}
	ErrForbidden       = access.Problem{Status: 403, Code: "forbidden"}
	ErrTargetForbidden = access.Problem{Status: 403, Code: "ticket_target_forbidden"}
	ErrTicketNotFound  = access.Problem{Status: 404, Code: "not_found"}
	ErrTicketConflict  = access.Problem{Status: 409, Code: "ticket_conflict"}
	ErrTicketClosed    = access.Problem{Status: 409, Code: "ticket_closed"}
)

const (
	VisibilityPublic   = "public"
	VisibilityInternal = "internal"
)

var validCategories = map[string]bool{
	"general": true, "billing": true, "technical": true, "abuse": true,
}

var validPriorities = map[string]bool{
	"low": true, "normal": true, "high": true, "urgent": true,
}

var validStates = map[string]bool{
	"open": true, "pending_support": true, "pending_user": true, "closed": true,
}

type Store struct {
	DB      *sql.DB
	DataDir string
}

type Ticket struct {
	ID                  string          `json:"id"`
	TicketNo            string          `json:"ticketNo"`
	UserID              string          `json:"userId,omitempty"`
	UserEmail           string          `json:"userEmail,omitempty"`
	UserName            string          `json:"userName,omitempty"`
	OrderID             string          `json:"orderId,omitempty"`
	OrderNo             string          `json:"orderNo,omitempty"`
	ServiceID           string          `json:"serviceId,omitempty"`
	ServiceNo           string          `json:"serviceNo,omitempty"`
	ServiceName         string          `json:"serviceName,omitempty"`
	AssigneeID          string          `json:"assigneeId,omitempty"`
	AssigneeName        string          `json:"assigneeName,omitempty"`
	Category            string          `json:"category"`
	Priority            string          `json:"priority"`
	Subject             string          `json:"subject"`
	State               string          `json:"state"`
	ClosedAt            string          `json:"closedAt,omitempty"`
	LastMessageAt       string          `json:"lastMessageAt"`
	LastPublicMessageAt string          `json:"lastPublicMessageAt"`
	Version             int64           `json:"version"`
	CreatedAt           string          `json:"createdAt"`
	UpdatedAt           string          `json:"updatedAt"`
	Messages            []TicketMessage `json:"messages,omitempty"`
}

type TicketMessage struct {
	ID          string       `json:"id"`
	TicketID    string       `json:"ticketId"`
	AuthorID    string       `json:"authorId"`
	AuthorName  string       `json:"authorName"`
	AuthorStaff bool         `json:"authorStaff"`
	Visibility  string       `json:"visibility"`
	Body        string       `json:"body"`
	CreatedAt   string       `json:"createdAt"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type Attachment struct {
	ID         string `json:"id"`
	TicketID   string `json:"ticketId"`
	MessageID  string `json:"messageId"`
	Filename   string `json:"filename"`
	MIME       string `json:"mime"`
	Bytes      int64  `json:"bytes"`
	Digest     string `json:"digest"`
	CreatedAt  string `json:"createdAt"`
	storageKey string
}

type StaffOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type CreateInput struct {
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	Category  string `json:"category"`
	Priority  string `json:"priority"`
	OrderID   string `json:"orderId"`
	ServiceID string `json:"serviceId"`
}

type ReplyInput struct {
	TicketID   string `json:"ticketId"`
	Body       string `json:"body"`
	Visibility string `json:"visibility"`
}

type AssignInput struct {
	TicketID   string `json:"ticketId"`
	Version    int64  `json:"version"`
	AssigneeID string `json:"assigneeId"`
}

type StateInput struct {
	TicketID string `json:"ticketId"`
	Version  int64  `json:"version"`
	Action   string `json:"action"` // "close" or "reopen"
}

type QueueFilter struct {
	State     string
	Assignee  string // "", "unassigned", "me", or UUID
	Category  string
	Priority  string
	Query     string
	Sort      string // updated_at | created_at | priority | state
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

func newTicketNo() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "TK-" + time.Now().UTC().Format("20060102") + "-" + strings.ToUpper(hex.EncodeToString(b[:]))
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return "%" + s + "%"
}

// CreateTicket creates a user-owned ticket with an initial public message,
// verifying order/service ownership before insert and recording audit + plugin event.
func (s Store) CreateTicket(ctx context.Context, actor access.Account, in CreateInput, reqID string) (Ticket, TicketMessage, error) {
	if !actor.Has("ticket.use") {
		return Ticket{}, TicketMessage{}, ErrForbidden
	}
	subject, ok := cleanText(in.Subject, 1, 160)
	if !ok {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}
	body, ok := cleanText(in.Body, 1, 8000)
	if !ok {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}
	category := strings.TrimSpace(in.Category)
	if category == "" {
		category = "general"
	}
	if !validCategories[category] {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}
	priority := strings.TrimSpace(in.Priority)
	if priority == "" {
		priority = "normal"
	}
	if !validPriorities[priority] {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}
	orderID := strings.TrimSpace(in.OrderID)
	serviceID := strings.TrimSpace(in.ServiceID)
	if orderID != "" && !catalog.ValidID(orderID) {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}
	if serviceID != "" && !catalog.ValidID(serviceID) {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}
	defer tx.Rollback()

	// Strictly enforce ownership of linked order and/or service.
	if orderID != "" {
		var ownerID string
		err := tx.QueryRowContext(ctx, `SELECT user_id::text FROM orders WHERE id=$1`, orderID).Scan(&ownerID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && ownerID != actor.ID) {
			return Ticket{}, TicketMessage{}, ErrTargetForbidden
		}
		if err != nil {
			return Ticket{}, TicketMessage{}, err
		}
	}
	if serviceID != "" {
		var ownerID string
		err := tx.QueryRowContext(ctx, `SELECT user_id::text FROM services WHERE id=$1`, serviceID).Scan(&ownerID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && ownerID != actor.ID) {
			return Ticket{}, TicketMessage{}, ErrTargetForbidden
		}
		if err != nil {
			return Ticket{}, TicketMessage{}, err
		}
	}

	var orderParam, serviceParam any
	if orderID != "" {
		orderParam = orderID
	}
	if serviceID != "" {
		serviceParam = serviceID
	}

	ticketNo := newTicketNo()
	var ticketID string
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO tickets(ticket_no,user_id,order_id,service_id,category,priority,subject,state)
 VALUES($1,$2,$3,$4,$5,$6,$7,'open')
 RETURNING id::text,created_at`,
		ticketNo, actor.ID, orderParam, serviceParam, category, priority, subject).Scan(&ticketID, &createdAt)
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	var msgID string
	var msgAt time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO ticket_messages(ticket_id,author_id,visibility,body)
 VALUES($1,$2,'public',$3) RETURNING id::text,created_at`, ticketID, actor.ID, body).Scan(&msgID, &msgAt)
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'ticket.create',$2,'success',$3)`, actor.ID, ticketID, reqID); err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	// Emit desensitized plugin event (PLAN.md 6.3: no message body, contact info, or attachments).
	_, _ = extensions.EmitEvent(ctx, tx, "ticket.opened", ticketID, 1, reqID, map[string]any{
		"ticketId": ticketID,
		"ticketNo": ticketNo,
		"category": category,
		"priority": priority,
		"state":    "open",
	})

	if err = tx.Commit(); err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	tkt, err := s.GetUserTicket(ctx, actor, ticketID)
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}
	msg := TicketMessage{
		ID: msgID, TicketID: ticketID, AuthorID: actor.ID,
		AuthorName: displayName(actor.Name, actor.Email), Visibility: VisibilityPublic,
		Body: body, CreatedAt: msgAt.UTC().Format(time.RFC3339),
	}
	return tkt, msg, nil
}

func displayName(name, email string) string {
	if strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return email
}

func (s Store) ListUserTickets(ctx context.Context, actor access.Account, f QueueFilter) ([]Ticket, error) {
	if !actor.Has("ticket.use") {
		return nil, ErrForbidden
	}
	if err := validateFilter(f, false); err != nil {
		return nil, err
	}
	conds := []string{"t.user_id=$1"}
	args := []any{actor.ID}
	if f.State != "" {
		args = append(args, f.State)
		conds = append(conds, fmt.Sprintf("t.state=$%d", len(args)))
	}
	if f.Category != "" {
		args = append(args, f.Category)
		conds = append(conds, fmt.Sprintf("t.category=$%d", len(args)))
	}
	if f.Query != "" {
		args = append(args, escapeLike(f.Query))
		conds = append(conds, fmt.Sprintf("(t.ticket_no ILIKE $%d ESCAPE '\\' OR t.subject ILIKE $%d ESCAPE '\\')", len(args), len(args)))
	}
	orderBy := sortClause(f.Sort, f.Direction, false)
	args = append(args, f.Offset)
	query := `SELECT t.id::text,t.ticket_no,
 coalesce(t.order_id::text,''),coalesce(o.order_no,''),
 coalesce(t.service_id::text,''),coalesce(sv.service_no,''),coalesce(oi.snapshot->>'productName',''),
 coalesce(t.assignee_id::text,''),coalesce(nullif(a.display_name,''),coalesce(a.email_norm,'')),
 t.category,t.priority,t.subject,t.state,t.closed_at,t.last_public_message_at,t.last_public_message_at,
 t.version,t.created_at,t.updated_at
 FROM tickets t
 LEFT JOIN orders o ON o.id=t.order_id
 LEFT JOIN services sv ON sv.id=t.service_id
 LEFT JOIN order_items oi ON oi.id=sv.origin_item_id
 LEFT JOIN users a ON a.id=t.assignee_id
 WHERE ` + strings.Join(conds, " AND ") + `
 ORDER BY ` + orderBy + ` LIMIT 30 OFFSET ` + fmt.Sprintf("$%d", len(args))

	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Ticket{}
	for rows.Next() {
		var t Ticket
		var closedAt sql.NullTime
		var lastMsg, lastPub, created, updated time.Time
		if err := rows.Scan(
			&t.ID, &t.TicketNo,
			&t.OrderID, &t.OrderNo,
			&t.ServiceID, &t.ServiceNo, &t.ServiceName,
			&t.AssigneeID, &t.AssigneeName,
			&t.Category, &t.Priority, &t.Subject, &t.State, &closedAt,
			&lastMsg, &lastPub, &t.Version, &created, &updated,
		); err != nil {
			return nil, err
		}
		if closedAt.Valid {
			t.ClosedAt = closedAt.Time.UTC().Format(time.RFC3339)
		}
		t.LastMessageAt = lastPub.UTC().Format(time.RFC3339)
		t.LastPublicMessageAt = lastPub.UTC().Format(time.RFC3339)
		t.CreatedAt = created.UTC().Format(time.RFC3339)
		t.UpdatedAt = updated.UTC().Format(time.RFC3339)
		// Never leak internal assignee email to ordinary users; mask to generic label if set.
		if t.AssigneeID != "" {
			t.AssigneeID = ""
			t.AssigneeName = "客服团队"
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetUserTicket loads a single ticket owned by actor, strictly returning ONLY
// visibility='public' messages and their attachments. Internal notes and their
// attachments are never queried or returned.
func (s Store) GetUserTicket(ctx context.Context, actor access.Account, ticketID string) (Ticket, error) {
	if !actor.Has("ticket.use") {
		return Ticket{}, ErrForbidden
	}
	if !catalog.ValidID(ticketID) {
		return Ticket{}, ErrInvalidTicket
	}
	var t Ticket
	var ownerID string
	var closedAt sql.NullTime
	var lastPub, created, updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT t.id::text,t.ticket_no,t.user_id::text,
 coalesce(t.order_id::text,''),coalesce(o.order_no,''),
 coalesce(t.service_id::text,''),coalesce(sv.service_no,''),coalesce(oi.snapshot->>'productName',''),
 coalesce(t.assignee_id::text,''),
 t.category,t.priority,t.subject,t.state,t.closed_at,t.last_public_message_at,
 t.version,t.created_at,t.updated_at
 FROM tickets t
 LEFT JOIN orders o ON o.id=t.order_id
 LEFT JOIN services sv ON sv.id=t.service_id
 LEFT JOIN order_items oi ON oi.id=sv.origin_item_id
 WHERE t.id=$1`, ticketID).Scan(
		&t.ID, &t.TicketNo, &ownerID,
		&t.OrderID, &t.OrderNo,
		&t.ServiceID, &t.ServiceNo, &t.ServiceName,
		&t.AssigneeID,
		&t.Category, &t.Priority, &t.Subject, &t.State, &closedAt,
		&lastPub, &t.Version, &created, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, ErrTicketNotFound
	}
	if err != nil {
		return Ticket{}, err
	}
	if ownerID != actor.ID {
		return Ticket{}, ErrForbidden
	}
	if closedAt.Valid {
		t.ClosedAt = closedAt.Time.UTC().Format(time.RFC3339)
	}
	t.LastMessageAt = lastPub.UTC().Format(time.RFC3339)
	t.LastPublicMessageAt = lastPub.UTC().Format(time.RFC3339)
	t.CreatedAt = created.UTC().Format(time.RFC3339)
	t.UpdatedAt = updated.UTC().Format(time.RFC3339)
	if t.AssigneeID != "" {
		t.AssigneeID = ""
		t.AssigneeName = "客服团队"
	}
	msgs, err := s.loadMessages(ctx, ticketID, ownerID, false)
	if err != nil {
		return Ticket{}, err
	}
	t.Messages = msgs
	return t, nil
}

func (s Store) ListAdminTickets(ctx context.Context, actor access.Account, f QueueFilter) ([]Ticket, []StaffOption, error) {
	if !actor.Has("ticket.reply") && !actor.Has("ticket.manage") {
		return nil, nil, ErrForbidden
	}
	if err := validateFilter(f, true); err != nil {
		return nil, nil, err
	}
	conds := []string{"true"}
	args := []any{}
	if f.State != "" {
		args = append(args, f.State)
		conds = append(conds, fmt.Sprintf("t.state=$%d", len(args)))
	}
	switch f.Assignee {
	case "":
	case "unassigned":
		conds = append(conds, "t.assignee_id IS NULL")
	case "me":
		args = append(args, actor.ID)
		conds = append(conds, fmt.Sprintf("t.assignee_id=$%d", len(args)))
	default:
		args = append(args, f.Assignee)
		conds = append(conds, fmt.Sprintf("t.assignee_id=$%d", len(args)))
	}
	if f.Category != "" {
		args = append(args, f.Category)
		conds = append(conds, fmt.Sprintf("t.category=$%d", len(args)))
	}
	if f.Priority != "" {
		args = append(args, f.Priority)
		conds = append(conds, fmt.Sprintf("t.priority=$%d", len(args)))
	}
	if f.Query != "" {
		args = append(args, escapeLike(f.Query))
		conds = append(conds, fmt.Sprintf("(t.ticket_no ILIKE $%d ESCAPE '\\' OR t.subject ILIKE $%d ESCAPE '\\' OR u.email_norm ILIKE $%d ESCAPE '\\')", len(args), len(args), len(args)))
	}
	orderBy := sortClause(f.Sort, f.Direction, true)
	args = append(args, f.Offset)
	query := `SELECT t.id::text,t.ticket_no,t.user_id::text,u.email_norm,coalesce(u.display_name,''),
 coalesce(t.order_id::text,''),coalesce(o.order_no,''),
 coalesce(t.service_id::text,''),coalesce(sv.service_no,''),coalesce(oi.snapshot->>'productName',''),
 coalesce(t.assignee_id::text,''),coalesce(nullif(a.display_name,''),coalesce(a.email_norm,'')),
 t.category,t.priority,t.subject,t.state,t.closed_at,t.last_message_at,t.last_public_message_at,
 t.version,t.created_at,t.updated_at
 FROM tickets t
 JOIN users u ON u.id=t.user_id
 LEFT JOIN orders o ON o.id=t.order_id
 LEFT JOIN services sv ON sv.id=t.service_id
 LEFT JOIN order_items oi ON oi.id=sv.origin_item_id
 LEFT JOIN users a ON a.id=t.assignee_id
 WHERE ` + strings.Join(conds, " AND ") + `
 ORDER BY ` + orderBy + ` LIMIT 50 OFFSET ` + fmt.Sprintf("$%d", len(args))

	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []Ticket{}
	for rows.Next() {
		var t Ticket
		var closedAt sql.NullTime
		var lastMsg, lastPub, created, updated time.Time
		if err := rows.Scan(
			&t.ID, &t.TicketNo, &t.UserID, &t.UserEmail, &t.UserName,
			&t.OrderID, &t.OrderNo,
			&t.ServiceID, &t.ServiceNo, &t.ServiceName,
			&t.AssigneeID, &t.AssigneeName,
			&t.Category, &t.Priority, &t.Subject, &t.State, &closedAt,
			&lastMsg, &lastPub, &t.Version, &created, &updated,
		); err != nil {
			return nil, nil, err
		}
		if closedAt.Valid {
			t.ClosedAt = closedAt.Time.UTC().Format(time.RFC3339)
		}
		t.LastMessageAt = lastMsg.UTC().Format(time.RFC3339)
		t.LastPublicMessageAt = lastPub.UTC().Format(time.RFC3339)
		t.CreatedAt = created.UTC().Format(time.RFC3339)
		t.UpdatedAt = updated.UTC().Format(time.RFC3339)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	staff, err := s.listAssignableStaff(ctx)
	if err != nil {
		return nil, nil, err
	}
	return out, staff, nil
}

func (s Store) listAssignableStaff(ctx context.Context) ([]StaffOption, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT u.id::text,coalesce(nullif(u.display_name,''),u.email_norm),u.email_norm
 FROM users u
 JOIN user_roles ur ON ur.user_id=u.id
 JOIN role_permissions rp ON rp.role_id=ur.role_id
 JOIN permissions p ON p.id=rp.permission_id
 WHERE u.status='active' AND p.code IN ('ticket.reply','ticket.manage')
 ORDER BY 2,3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StaffOption{}
	for rows.Next() {
		var opt StaffOption
		if err := rows.Scan(&opt.ID, &opt.Name, &opt.Email); err != nil {
			return nil, err
		}
		out = append(out, opt)
	}
	return out, rows.Err()
}

func (s Store) GetAdminTicket(ctx context.Context, actor access.Account, ticketID string) (Ticket, error) {
	if !actor.Has("ticket.reply") && !actor.Has("ticket.manage") {
		return Ticket{}, ErrForbidden
	}
	if !catalog.ValidID(ticketID) {
		return Ticket{}, ErrInvalidTicket
	}
	var t Ticket
	var closedAt sql.NullTime
	var lastMsg, lastPub, created, updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT t.id::text,t.ticket_no,t.user_id::text,u.email_norm,coalesce(u.display_name,''),
 coalesce(t.order_id::text,''),coalesce(o.order_no,''),
 coalesce(t.service_id::text,''),coalesce(sv.service_no,''),coalesce(oi.snapshot->>'productName',''),
 coalesce(t.assignee_id::text,''),coalesce(nullif(a.display_name,''),coalesce(a.email_norm,'')),
 t.category,t.priority,t.subject,t.state,t.closed_at,t.last_message_at,t.last_public_message_at,
 t.version,t.created_at,t.updated_at
 FROM tickets t
 JOIN users u ON u.id=t.user_id
 LEFT JOIN orders o ON o.id=t.order_id
 LEFT JOIN services sv ON sv.id=t.service_id
 LEFT JOIN order_items oi ON oi.id=sv.origin_item_id
 LEFT JOIN users a ON a.id=t.assignee_id
 WHERE t.id=$1`, ticketID).Scan(
		&t.ID, &t.TicketNo, &t.UserID, &t.UserEmail, &t.UserName,
		&t.OrderID, &t.OrderNo,
		&t.ServiceID, &t.ServiceNo, &t.ServiceName,
		&t.AssigneeID, &t.AssigneeName,
		&t.Category, &t.Priority, &t.Subject, &t.State, &closedAt,
		&lastMsg, &lastPub, &t.Version, &created, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, ErrTicketNotFound
	}
	if err != nil {
		return Ticket{}, err
	}
	if closedAt.Valid {
		t.ClosedAt = closedAt.Time.UTC().Format(time.RFC3339)
	}
	t.LastMessageAt = lastMsg.UTC().Format(time.RFC3339)
	t.LastPublicMessageAt = lastPub.UTC().Format(time.RFC3339)
	t.CreatedAt = created.UTC().Format(time.RFC3339)
	t.UpdatedAt = updated.UTC().Format(time.RFC3339)

	msgs, err := s.loadMessages(ctx, ticketID, t.UserID, true)
	if err != nil {
		return Ticket{}, err
	}
	t.Messages = msgs
	return t, nil
}

func (s Store) loadMessages(ctx context.Context, ticketID, ownerID string, includeInternal bool) ([]TicketMessage, error) {
	visClause := "AND m.visibility='public'"
	if includeInternal {
		visClause = ""
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT m.id::text,m.ticket_id::text,m.author_id::text,
 coalesce(nullif(u.display_name,''),u.email_norm),m.visibility,m.body,m.created_at
 FROM ticket_messages m
 JOIN users u ON u.id=m.author_id
 WHERE m.ticket_id=$1 `+visClause+`
 ORDER BY m.created_at ASC, m.id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	msgs := []TicketMessage{}
	byID := map[string]int{}
	for rows.Next() {
		var m TicketMessage
		var created time.Time
		if err := rows.Scan(&m.ID, &m.TicketID, &m.AuthorID, &m.AuthorName, &m.Visibility, &m.Body, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = created.UTC().Format(time.RFC3339)
		m.AuthorStaff = m.AuthorID != ownerID
		if !includeInternal && m.AuthorStaff {
			// Mask staff email from ordinary user views.
			m.AuthorName = "客服支持"
		}
		byID[m.ID] = len(msgs)
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return msgs, nil
	}

	attVis := "AND m.visibility='public'"
	if includeInternal {
		attVis = ""
	}
	arows, err := s.DB.QueryContext(ctx, `SELECT a.id::text,a.ticket_id::text,a.message_id::text,
 a.filename,a.mime,a.bytes,a.digest,a.created_at
 FROM attachments a
 JOIN ticket_messages m ON m.id=a.message_id
 WHERE a.ticket_id=$1 `+attVis+`
 ORDER BY a.created_at ASC, a.id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	for arows.Next() {
		var att Attachment
		var created time.Time
		if err := arows.Scan(&att.ID, &att.TicketID, &att.MessageID, &att.Filename, &att.MIME, &att.Bytes, &att.Digest, &created); err != nil {
			return nil, err
		}
		att.CreatedAt = created.UTC().Format(time.RFC3339)
		if idx, ok := byID[att.MessageID]; ok {
			msgs[idx].Attachments = append(msgs[idx].Attachments, att)
		}
	}
	return msgs, arows.Err()
}

// ReplyTicket appends a public reply (user or staff) or an internal note (staff only).
func (s Store) ReplyTicket(ctx context.Context, actor access.Account, in ReplyInput, isAdmin bool, reqID string) (Ticket, TicketMessage, error) {
	if isAdmin {
		if !actor.Has("ticket.reply") {
			return Ticket{}, TicketMessage{}, ErrForbidden
		}
	} else {
		if !actor.Has("ticket.use") {
			return Ticket{}, TicketMessage{}, ErrForbidden
		}
	}
	if !catalog.ValidID(in.TicketID) {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}
	body, ok := cleanText(in.Body, 1, 8000)
	if !ok {
		return Ticket{}, TicketMessage{}, ErrInvalidTicket
	}

	visibility := VisibilityPublic
	if isAdmin {
		switch strings.TrimSpace(in.Visibility) {
		case "", VisibilityPublic:
			visibility = VisibilityPublic
		case VisibilityInternal:
			visibility = VisibilityInternal
		default:
			return Ticket{}, TicketMessage{}, ErrInvalidTicket
		}
	} else if strings.TrimSpace(in.Visibility) != "" && strings.TrimSpace(in.Visibility) != VisibilityPublic {
		// Users can NEVER create internal notes.
		return Ticket{}, TicketMessage{}, ErrForbidden
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}
	defer tx.Rollback()

	var ownerID, ticketNo, state string
	var assignee sql.NullString
	var version int64
	err = tx.QueryRowContext(ctx, `SELECT user_id::text,ticket_no,state,assignee_id::text,version
 FROM tickets WHERE id=$1 FOR UPDATE`, in.TicketID).Scan(&ownerID, &ticketNo, &state, &assignee, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, TicketMessage{}, ErrTicketNotFound
	}
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}
	if !isAdmin && ownerID != actor.ID {
		return Ticket{}, TicketMessage{}, ErrForbidden
	}
	if state == "closed" && visibility == VisibilityPublic {
		return Ticket{}, TicketMessage{}, ErrTicketClosed
	}

	var msgID string
	var msgAt time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO ticket_messages(ticket_id,author_id,visibility,body)
 VALUES($1,$2,$3,$4) RETURNING id::text,created_at`, in.TicketID, actor.ID, visibility, body).Scan(&msgID, &msgAt)
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	nextVersion := version + 1
	if visibility == VisibilityInternal {
		// Internal notes do NOT alter ticket public state or last_public_message_at.
		_, err = tx.ExecContext(ctx, `UPDATE tickets
 SET last_message_at=now(),updated_at=now(),version=$2
 WHERE id=$1`, in.TicketID, nextVersion)
	} else if isAdmin {
		nextState := "pending_user"
		assigneeVal := any(actor.ID)
		if assignee.Valid && assignee.String != "" {
			assigneeVal = assignee.String
		}
		_, err = tx.ExecContext(ctx, `UPDATE tickets
 SET state=$2,assignee_id=$3,last_message_at=now(),last_public_message_at=now(),updated_at=now(),version=$4
 WHERE id=$1`, in.TicketID, nextState, assigneeVal, nextVersion)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE tickets
 SET state='pending_support',last_message_at=now(),last_public_message_at=now(),updated_at=now(),version=$2
 WHERE id=$1`, in.TicketID, nextVersion)
	}
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	auditAction := "ticket.reply"
	if isAdmin && visibility == VisibilityInternal {
		auditAction = "ticket.note_internal"
	} else if isAdmin {
		auditAction = "ticket.reply_public"
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,$2,$3,'success',$4)`, actor.ID, auditAction, in.TicketID, reqID); err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	// Only emit public reply event; internal notes NEVER trigger user/external notifications!
	if visibility == VisibilityPublic {
		_, _ = extensions.EmitEvent(ctx, tx, "ticket.replied", in.TicketID, nextVersion, reqID, map[string]any{
			"ticketId": in.TicketID,
			"ticketNo": ticketNo,
			"byStaff":  isAdmin,
		})
	}

	if err = tx.Commit(); err != nil {
		return Ticket{}, TicketMessage{}, err
	}

	var t Ticket
	if isAdmin {
		t, err = s.GetAdminTicket(ctx, actor, in.TicketID)
	} else {
		t, err = s.GetUserTicket(ctx, actor, in.TicketID)
	}
	if err != nil {
		return Ticket{}, TicketMessage{}, err
	}
	msg := TicketMessage{
		ID: msgID, TicketID: in.TicketID, AuthorID: actor.ID,
		AuthorName: displayName(actor.Name, actor.Email), AuthorStaff: isAdmin,
		Visibility: visibility, Body: body, CreatedAt: msgAt.UTC().Format(time.RFC3339),
	}
	return t, msg, nil
}

func (s Store) AssignTicket(ctx context.Context, actor access.Account, in AssignInput, reqID string) (Ticket, error) {
	if !actor.Has("ticket.manage") {
		return Ticket{}, ErrForbidden
	}
	if !catalog.ValidID(in.TicketID) || in.Version < 1 {
		return Ticket{}, ErrInvalidTicket
	}
	assigneeID := strings.TrimSpace(in.AssigneeID)
	if assigneeID != "" && !catalog.ValidID(assigneeID) {
		return Ticket{}, ErrInvalidTicket
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()

	var assigneeParam any
	if assigneeID != "" {
		var ok bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM users u
 JOIN user_roles ur ON ur.user_id=u.id
 JOIN role_permissions rp ON rp.role_id=ur.role_id
 JOIN permissions p ON p.id=rp.permission_id
 WHERE u.id=$1 AND u.status='active' AND p.code IN ('ticket.reply','ticket.manage')
)`, assigneeID).Scan(&ok)
		if err != nil {
			return Ticket{}, err
		}
		if !ok {
			return Ticket{}, ErrInvalidTicket
		}
		assigneeParam = assigneeID
	}

	res, err := tx.ExecContext(ctx, `UPDATE tickets
 SET assignee_id=$2,version=version+1,updated_at=now()
 WHERE id=$1 AND version=$3`, in.TicketID, assigneeParam, in.Version)
	if err != nil {
		return Ticket{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		var exists bool
		_ = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tickets WHERE id=$1)`, in.TicketID).Scan(&exists)
		if !exists {
			return Ticket{}, ErrTicketNotFound
		}
		return Ticket{}, ErrTicketConflict
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'ticket.assign',$2,'success',$3)`, actor.ID, in.TicketID, reqID); err != nil {
		return Ticket{}, err
	}
	if err = tx.Commit(); err != nil {
		return Ticket{}, err
	}
	return s.GetAdminTicket(ctx, actor, in.TicketID)
}

func (s Store) SetTicketState(ctx context.Context, actor access.Account, in StateInput, isAdmin bool, reqID string) (Ticket, error) {
	if !catalog.ValidID(in.TicketID) || in.Version < 1 {
		return Ticket{}, ErrInvalidTicket
	}
	action := strings.TrimSpace(in.Action)
	if isAdmin {
		if !actor.Has("ticket.manage") && !actor.Has("ticket.reply") {
			return Ticket{}, ErrForbidden
		}
		if action != "close" && action != "reopen" {
			return Ticket{}, ErrInvalidTicket
		}
	} else {
		if !actor.Has("ticket.use") {
			return Ticket{}, ErrForbidden
		}
		if action != "close" {
			return Ticket{}, ErrForbidden
		}
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()

	var ownerID, ticketNo, state string
	var version int64
	err = tx.QueryRowContext(ctx, `SELECT user_id::text,ticket_no,state,version
 FROM tickets WHERE id=$1 FOR UPDATE`, in.TicketID).Scan(&ownerID, &ticketNo, &state, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, ErrTicketNotFound
	}
	if err != nil {
		return Ticket{}, err
	}
	if !isAdmin && ownerID != actor.ID {
		return Ticket{}, ErrForbidden
	}
	if version != in.Version {
		return Ticket{}, ErrTicketConflict
	}
	nextVersion := version + 1
	if action == "close" {
		if state == "closed" {
			return Ticket{}, ErrTicketClosed
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tickets
 SET state='closed',closed_at=now(),closed_by=$2,version=$3,updated_at=now()
 WHERE id=$1`, in.TicketID, actor.ID, nextVersion); err != nil {
			return Ticket{}, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'ticket.close',$2,'success',$3)`, actor.ID, in.TicketID, reqID); err != nil {
			return Ticket{}, err
		}
		_, _ = extensions.EmitEvent(ctx, tx, "ticket.closed", in.TicketID, nextVersion, reqID, map[string]any{
			"ticketId": in.TicketID,
			"ticketNo": ticketNo,
			"byStaff":  isAdmin,
		})
	} else {
		if state != "closed" {
			return Ticket{}, ErrTicketConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tickets
 SET state='open',closed_at=NULL,closed_by=NULL,version=$2,updated_at=now()
 WHERE id=$1`, in.TicketID, nextVersion); err != nil {
			return Ticket{}, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'ticket.reopen',$2,'success',$3)`, actor.ID, in.TicketID, reqID); err != nil {
			return Ticket{}, err
		}
	}

	if err = tx.Commit(); err != nil {
		return Ticket{}, err
	}
	if isAdmin {
		return s.GetAdminTicket(ctx, actor, in.TicketID)
	}
	return s.GetUserTicket(ctx, actor, in.TicketID)
}

// UploadAttachment validates content & quotas, writes to the private 0700/0600
// attachment directory under a random storage key, and records metadata linked
// to the target message (inheriting its visibility).
func (s Store) UploadAttachment(ctx context.Context, actor access.Account, ticketID, messageID, filename string, data []byte, isAdmin bool, reqID string) (Attachment, error) {
	if isAdmin {
		if !actor.Has("ticket.reply") {
			return Attachment{}, ErrForbidden
		}
	} else {
		if !actor.Has("ticket.use") {
			return Attachment{}, ErrForbidden
		}
	}
	if !catalog.ValidID(ticketID) || !catalog.ValidID(messageID) {
		return Attachment{}, ErrInvalidTicket
	}
	cleanName, detectedMIME, digestHex, err := ValidateAndSniff(filename, data)
	if err != nil {
		return Attachment{}, err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Attachment{}, err
	}
	defer tx.Rollback()

	var ownerID, state string
	err = tx.QueryRowContext(ctx, `SELECT user_id::text,state FROM tickets WHERE id=$1 FOR UPDATE`, ticketID).Scan(&ownerID, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, ErrTicketNotFound
	}
	if err != nil {
		return Attachment{}, err
	}
	if !isAdmin && ownerID != actor.ID {
		return Attachment{}, ErrForbidden
	}

	var msgAuthorID, msgVisibility string
	err = tx.QueryRowContext(ctx, `SELECT author_id::text,visibility FROM ticket_messages WHERE id=$1 AND ticket_id=$2`, messageID, ticketID).Scan(&msgAuthorID, &msgVisibility)
	if errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, ErrTicketNotFound
	}
	if err != nil {
		return Attachment{}, err
	}
	if !isAdmin {
		if msgVisibility != VisibilityPublic || msgAuthorID != actor.ID {
			return Attachment{}, ErrForbidden
		}
		if state == "closed" {
			return Attachment{}, ErrTicketClosed
		}
	} else if msgAuthorID != actor.ID {
		return Attachment{}, ErrForbidden
	}

	var msgCount, ticketCount int
	if err := tx.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM attachments WHERE message_id=$1),
 (SELECT count(*) FROM attachments WHERE ticket_id=$2)`, messageID, ticketID).Scan(&msgCount, &ticketCount); err != nil {
		return Attachment{}, err
	}
	if msgCount >= MaxAttachmentsPerMessage || ticketCount >= MaxAttachmentsPerTicket {
		return Attachment{}, ErrAttachmentLimit
	}

	blobs := NewAttachmentStore(s.DataDir)
	storageKey, err := blobs.Save(data)
	if err != nil {
		return Attachment{}, err
	}

	var att Attachment
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO attachments(ticket_id,message_id,uploader_id,filename,storage_key,mime,bytes,digest)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8)
 RETURNING id::text,created_at`,
		ticketID, messageID, actor.ID, cleanName, storageKey, detectedMIME, int64(len(data)), digestHex).Scan(&att.ID, &createdAt)
	if err != nil {
		blobs.DeleteBestEffort(storageKey)
		return Attachment{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'ticket.attachment_upload',$2,'success',$3)`, actor.ID, att.ID, reqID); err != nil {
		blobs.DeleteBestEffort(storageKey)
		return Attachment{}, err
	}
	if err = tx.Commit(); err != nil {
		blobs.DeleteBestEffort(storageKey)
		return Attachment{}, err
	}

	att.TicketID = ticketID
	att.MessageID = messageID
	att.Filename = cleanName
	att.MIME = detectedMIME
	att.Bytes = int64(len(data))
	att.Digest = digestHex
	att.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	return att, nil
}

// DownloadAttachment re-verifies ticket ownership and message visibility before
// reading from private storage. Internal-note attachments are strictly blocked
// from non-staff accounts, and cross-user ticket attachments are strictly denied.
func (s Store) DownloadAttachment(ctx context.Context, actor access.Account, attachmentID string) (Attachment, []byte, error) {
	if actor.ID == "" {
		return Attachment{}, nil, ErrForbidden
	}
	if !catalog.ValidID(attachmentID) {
		return Attachment{}, nil, ErrAttachmentNotFound
	}
	var att Attachment
	var ownerID, visibility string
	var createdAt time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT a.id::text,a.ticket_id::text,a.message_id::text,
 a.filename,a.storage_key,a.mime,a.bytes,a.digest,a.created_at,
 t.user_id::text,m.visibility
 FROM attachments a
 JOIN ticket_messages m ON m.id=a.message_id
 JOIN tickets t ON t.id=a.ticket_id
 WHERE a.id=$1`, attachmentID).Scan(
		&att.ID, &att.TicketID, &att.MessageID,
		&att.Filename, &att.storageKey, &att.MIME, &att.Bytes, &att.Digest, &createdAt,
		&ownerID, &visibility,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, nil, ErrAttachmentNotFound
	}
	if err != nil {
		return Attachment{}, nil, err
	}
	isStaff := actor.Has("ticket.reply") || actor.Has("ticket.manage")
	if visibility == VisibilityInternal {
		if !isStaff {
			return Attachment{}, nil, ErrForbidden
		}
	} else {
		if !isStaff && (!actor.Has("ticket.use") || ownerID != actor.ID) {
			return Attachment{}, nil, ErrForbidden
		}
	}

	att.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	blobs := NewAttachmentStore(s.DataDir)
	data, err := blobs.Read(att.storageKey, att.Digest)
	if err != nil {
		return Attachment{}, nil, err
	}
	return att, data, nil
}

func validateFilter(f QueueFilter, admin bool) error {
	if f.State != "" && !validStates[f.State] {
		return ErrInvalidFilter
	}
	if f.Category != "" && !validCategories[f.Category] {
		return ErrInvalidFilter
	}
	if f.Priority != "" && !validPriorities[f.Priority] {
		return ErrInvalidFilter
	}
	if f.Assignee != "" {
		if !admin {
			return ErrInvalidFilter
		}
		if f.Assignee != "unassigned" && f.Assignee != "me" && !catalog.ValidID(f.Assignee) {
			return ErrInvalidFilter
		}
	}
	if len(f.Query) > 100 || strings.ContainsRune(f.Query, 0) {
		return ErrInvalidFilter
	}
	if f.Direction != "" && f.Direction != "asc" && f.Direction != "desc" {
		return ErrInvalidFilter
	}
	switch f.Sort {
	case "", "updated_at", "created_at", "priority", "state":
	default:
		return ErrInvalidFilter
	}
	if f.Offset < 0 || f.Offset > 1000000 {
		return ErrInvalidFilter
	}
	return nil
}

// sortClause maps strictly whitelisted sort keys to constant SQL expressions.
func sortClause(sortKey, direction string, admin bool) string {
	dir := "DESC"
	if direction == "asc" {
		dir = "ASC"
	}
	switch sortKey {
	case "created_at":
		return "t.created_at " + dir + ", t.id " + dir
	case "priority":
		return "CASE t.priority WHEN 'urgent' THEN 4 WHEN 'high' THEN 3 WHEN 'normal' THEN 2 ELSE 1 END " + dir + ", t.updated_at DESC, t.id DESC"
	case "state":
		return "CASE t.state WHEN 'open' THEN 1 WHEN 'pending_support' THEN 2 WHEN 'pending_user' THEN 3 ELSE 4 END " + dir + ", t.updated_at DESC, t.id DESC"
	default:
		if !admin {
			return "t.last_public_message_at " + dir + ", t.id " + dir
		}
		return "t.updated_at " + dir + ", t.id " + dir
	}
}
