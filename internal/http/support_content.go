package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/buildinfo"
	"ds-panel/internal/catalog"
	"ds-panel/internal/content"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/support"
)

const ticketAttachmentPrefix = "/api/v1/tickets/attachments/"

func isAttachmentDownloadPath(path string) (string, bool) {
	if !strings.HasPrefix(path, ticketAttachmentPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(path, ticketAttachmentPrefix)
	if id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}

func writeSupportErr(w http.ResponseWriter, err error) {
	var prob access.Problem
	if errors.As(err, &prob) {
		reject(w, prob.Status, prob.Code)
		return
	}
	reject(w, 503, "unavailable")
}

func newRequestID(ctx context.Context, run *install.Runtime) string {
	var id string
	_ = run.DB.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&id)
	return id
}

func parseTicketFilter(rawQuery string, admin bool) (string, support.QueueFilter, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", support.QueueFilter{}, support.ErrInvalidFilter
	}
	var id string
	var f support.QueueFilter
	for k, vs := range q {
		if len(vs) != 1 || len(vs[0]) > 256 || strings.ContainsRune(vs[0], 0) {
			return "", f, support.ErrInvalidFilter
		}
		v := vs[0]
		switch k {
		case "id":
			id = v
		case "state":
			f.State = v
		case "category":
			f.Category = v
		case "priority":
			if !admin {
				return "", f, support.ErrInvalidFilter
			}
			f.Priority = v
		case "assignee":
			if !admin {
				return "", f, support.ErrInvalidFilter
			}
			f.Assignee = v
		case "q":
			f.Query = strings.TrimSpace(v)
		case "sort":
			f.Sort = v
		case "direction":
			f.Direction = v
		case "offset":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 1000000 {
				return "", f, support.ErrInvalidFilter
			}
			f.Offset = n
		default:
			return "", f, support.ErrInvalidFilter
		}
	}
	return id, f, nil
}

func parseAnnouncementFilter(rawQuery string) (content.AdminFilter, error) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return content.AdminFilter{}, content.ErrInvalidFilter
	}
	var f content.AdminFilter
	for k, vs := range q {
		if len(vs) != 1 || len(vs[0]) > 256 || strings.ContainsRune(vs[0], 0) {
			return f, content.ErrInvalidFilter
		}
		v := vs[0]
		switch k {
		case "state":
			f.State = v
		case "audience":
			f.Audience = v
		case "q":
			f.Query = strings.TrimSpace(v)
		case "sort":
			f.Sort = v
		case "direction":
			f.Direction = v
		case "offset":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 1000000 {
				return f, content.ErrInvalidFilter
			}
			f.Offset = n
		default:
			return f, content.ErrInvalidFilter
		}
	}
	return f, nil
}

type adminOverview struct {
	Mode                   string `json:"mode"`
	Currency               string `json:"currency"`
	Version                string `json:"version,omitempty"`
	UpstreamConfigured     bool   `json:"upstreamConfigured"`
	PaymentConfigured      bool   `json:"paymentConfigured"`
	UnpaidOrders           int    `json:"unpaidOrders"`
	PendingDeliveries      int    `json:"pendingDeliveries"`
	LedgerFrozen           bool   `json:"ledgerFrozen"`
	SuspenseBalanceMinor   string `json:"suspenseBalanceMinor"`
	AnomalyPayments        int    `json:"anomalyPayments"`
	ManualRefunds          int    `json:"manualRefunds"`
	BacklogJobs            int    `json:"backlogJobs"`
	ReviewOutbox           int    `json:"reviewOutbox"`
	PendingOperations      int    `json:"pendingOperations"`
	ManualOperations       int    `json:"manualOperations"`
	ActiveServices         int    `json:"activeServices"`
	UnknownServices        int    `json:"unknownServices"`
	OpenTickets            int    `json:"openTickets"`
	UnassignedTickets      int    `json:"unassignedTickets"`
	TotalOpenTickets       int    `json:"totalOpenTickets"`
	ActiveAnnouncements    int    `json:"activeAnnouncements"`
	ScheduledAnnouncements int    `json:"scheduledAnnouncements"`
	PublicAnnouncements    int    `json:"publicAnnouncements"`
}

func (a *auth) supportContent(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	ctx := r.Context()

	// 1. Authenticated attachment download: GET /api/v1/tickets/attachments/{id}
	if r.Method == "GET" {
		if attID, ok := isAttachmentDownloadPath(r.URL.Path); ok {
			account, err := identity.Session(ctx, run.DB, token)
			if err != nil {
				reject(w, 503, "unavailable")
				return true
			}
			if account.ID == "" {
				reject(w, 401, "session_required")
				return true
			}
			st := support.Store{DB: run.DB, DataDir: run.DataDir}
			att, data, err := st.DownloadAttachment(ctx, account, attID)
			if err != nil {
				writeSupportErr(w, err)
				return true
			}
			w.Header().Set("Content-Type", att.MIME)
			w.Header().Set("Content-Disposition", support.ContentDispositionAttachment(att.Filename))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(200)
			_, _ = w.Write(data)
			return true
		}
	}

	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
	switch route {
	case "GET announcements",
		"GET admin/announcements",
		"POST admin/announcements",
		"POST admin/announcements/publish",
		"POST admin/announcements/withdraw",
		"GET tickets",
		"POST tickets",
		"POST tickets/reply",
		"POST tickets/state",
		"POST tickets/attachments",
		"GET admin/tickets",
		"POST admin/tickets/reply",
		"POST admin/tickets/assign",
		"POST admin/tickets/state",
		"POST admin/tickets/attachments",
		"GET admin/overview":
	default:
		return false
	}

	account, err := identity.Session(ctx, run.DB, token)
	if err != nil {
		reject(w, 503, "unavailable")
		return true
	}

	// GET /api/v1/announcements works for BOTH anonymous and authenticated visitors.
	if route == "GET announcements" {
		if r.URL.RawQuery != "" {
			reject(w, 400, "invalid_filter")
			return true
		}
		list, err := (content.Store{DB: run.DB}).ListVisible(ctx, time.Now().UTC(), account.ID != "")
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"announcements": list})
		return true
	}

	if account.ID == "" {
		reject(w, 401, "session_required")
		return true
	}

	sup := support.Store{DB: run.DB, DataDir: run.DataDir}
	cnt := content.Store{DB: run.DB}

	switch route {
	case "GET tickets", "GET admin/tickets":
		admin := route == "GET admin/tickets"
		id, filter, err := parseTicketFilter(r.URL.RawQuery, admin)
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		if id != "" {
			if !catalog.ValidID(id) {
				reject(w, 400, "invalid_ticket")
				return true
			}
			var t support.Ticket
			if admin {
				t, err = sup.GetAdminTicket(ctx, account, id)
			} else {
				t, err = sup.GetUserTicket(ctx, account, id)
			}
			if err != nil {
				writeSupportErr(w, err)
				return true
			}
			respond(w, 200, payload{"ticket": t})
			return true
		}
		if admin {
			list, staff, err := sup.ListAdminTickets(ctx, account, filter)
			if err != nil {
				writeSupportErr(w, err)
				return true
			}
			respond(w, 200, payload{"tickets": list, "staff": staff})
			return true
		}
		list, err := sup.ListUserTickets(ctx, account, filter)
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"tickets": list})
		return true

	case "POST tickets":
		var in support.CreateInput
		if !decode(w, r, &in, 32768) {
			return true
		}
		t, msg, err := sup.CreateTicket(ctx, account, in, newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 201, payload{"ticket": t, "message": msg})
		return true

	case "POST tickets/reply", "POST admin/tickets/reply":
		var in support.ReplyInput
		if !decode(w, r, &in, 32768) {
			return true
		}
		t, msg, err := sup.ReplyTicket(ctx, account, in, route == "POST admin/tickets/reply", newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"ticket": t, "message": msg})
		return true

	case "POST admin/tickets/assign":
		var in support.AssignInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		t, err := sup.AssignTicket(ctx, account, in, newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"ticket": t})
		return true

	case "POST tickets/state", "POST admin/tickets/state":
		var in support.StateInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		t, err := sup.SetTicketState(ctx, account, in, route == "POST admin/tickets/state", newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"ticket": t})
		return true

	case "POST tickets/attachments", "POST admin/tickets/attachments":
		isAdmin := route == "POST admin/tickets/attachments"
		r.Body = http.MaxBytesReader(w, r.Body, support.MaxAttachmentBytes+256*1024)
		if err := r.ParseMultipartForm(support.MaxAttachmentBytes + 64*1024); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				reject(w, 413, "attachment_too_large")
				return true
			}
			reject(w, 400, "invalid_attachment")
			return true
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		ticketID := strings.TrimSpace(r.FormValue("ticketId"))
		messageID := strings.TrimSpace(r.FormValue("messageId"))
		file, header, err := r.FormFile("file")
		if err != nil || header == nil {
			reject(w, 400, "invalid_attachment")
			return true
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, support.MaxAttachmentBytes+1))
		if err != nil {
			reject(w, 400, "invalid_attachment")
			return true
		}
		if len(raw) > support.MaxAttachmentBytes {
			reject(w, 413, "attachment_too_large")
			return true
		}
		att, err := sup.UploadAttachment(ctx, account, ticketID, messageID, header.Filename, raw, isAdmin, newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 201, payload{"attachment": att})
		return true

	case "GET admin/announcements":
		f, err := parseAnnouncementFilter(r.URL.RawQuery)
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		list, err := cnt.ListAdmin(ctx, account, f, time.Now().UTC())
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"announcements": list})
		return true

	case "POST admin/announcements":
		var in content.SaveInput
		if !decode(w, r, &in, 65536) {
			return true
		}
		ann, err := cnt.Save(ctx, account, in, time.Now().UTC(), newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"announcement": ann})
		return true

	case "POST admin/announcements/publish":
		var in content.ActionInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		ann, err := cnt.Publish(ctx, account, in, time.Now().UTC(), newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"announcement": ann})
		return true

	case "POST admin/announcements/withdraw":
		var in content.ActionInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		ann, err := cnt.Withdraw(ctx, account, in, time.Now().UTC(), newRequestID(ctx, run))
		if err != nil {
			writeSupportErr(w, err)
			return true
		}
		respond(w, 200, payload{"announcement": ann})
		return true

	case "GET admin/overview":
		if !account.Has("overview.read") {
			reject(w, 403, "forbidden")
			return true
		}
		if r.URL.RawQuery != "" {
			reject(w, 400, "invalid_filter")
			return true
		}
		ov, err := loadAdminOverview(ctx, run)
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		respond(w, 200, payload{"overview": ov})
		return true
	}

	return false
}

func loadAdminOverview(ctx context.Context, run *install.Runtime) (adminOverview, error) {
	ov := adminOverview{
		Mode:     run.Settings.Mode,
		Currency: run.Settings.Currency,
		Version:  buildinfo.Current().Version,
	}
	now := time.Now().UTC()
	var suspense int64
	err := run.DB.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT FROM upstream_accounts WHERE status='enabled' AND plugin_id<>'placeholder'),
 EXISTS(SELECT FROM payment_channels WHERE status='enabled' AND secret_ref IS NOT NULL),
 (SELECT count(*) FROM orders WHERE pay_state='unpaid' AND expires_at > $1),
 (SELECT count(*) FROM orders WHERE pay_state='paid' AND delivery_state IN ('waiting','processing','uncertain')),
 coalesce((SELECT frozen FROM ledger_control WHERE currency=$2), false),
 coalesce((SELECT sum(balance_minor) FROM accounts WHERE owner_type='suspense' AND currency=$2), 0),
 (SELECT count(*) FROM payments p WHERE p.state IN ('suspense','mismatch') AND NOT EXISTS (SELECT 1 FROM refunds r WHERE r.payment_id=p.id AND r.state='succeeded')),
 (SELECT count(*) FROM refunds WHERE state IN ('pending','manual')),
 (SELECT count(*) FROM jobs WHERE status IN ('queued','running')),
 (SELECT count(*) FROM event_deliveries WHERE state IN ('review','failed'))
   + (SELECT count(*) FROM plugin_event_deliveries WHERE state='isolated'),
 (SELECT count(*) FROM service_operations WHERE state IN ('queued','sending','pending','uncertain','checking')),
 (SELECT count(*) FROM service_operations WHERE state='manual'),
 (SELECT count(*) FROM services WHERE status='active'),
 (SELECT count(*) FROM services WHERE status='unknown'),
 (SELECT count(*) FROM tickets WHERE state IN ('open','pending_support')),
 (SELECT count(*) FROM tickets WHERE state IN ('open','pending_support') AND assignee_id IS NULL),
 (SELECT count(*) FROM tickets WHERE state <> 'closed'),
 (SELECT count(*) FROM announcements WHERE state IN ('scheduled','published') AND publish_at <= $1 AND (expire_at IS NULL OR expire_at > $1)),
 (SELECT count(*) FROM announcements WHERE state='scheduled' AND publish_at > $1 AND (expire_at IS NULL OR expire_at > $1)),
 (SELECT count(*) FROM announcements WHERE audience='public' AND state IN ('scheduled','published') AND publish_at <= $1 AND (expire_at IS NULL OR expire_at > $1))`,
		now, run.Settings.Currency).Scan(
		&ov.UpstreamConfigured, &ov.PaymentConfigured,
		&ov.UnpaidOrders, &ov.PendingDeliveries,
		&ov.LedgerFrozen, &suspense, &ov.AnomalyPayments, &ov.ManualRefunds,
		&ov.BacklogJobs, &ov.ReviewOutbox,
		&ov.PendingOperations, &ov.ManualOperations,
		&ov.ActiveServices, &ov.UnknownServices,
		&ov.OpenTickets, &ov.UnassignedTickets, &ov.TotalOpenTickets,
		&ov.ActiveAnnouncements, &ov.ScheduledAnnouncements, &ov.PublicAnnouncements,
	)
	if err != nil {
		return adminOverview{}, err
	}
	ov.SuspenseBalanceMinor = strconv.FormatInt(suspense, 10)
	return ov, nil
}
