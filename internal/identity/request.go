package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"ds-panel/internal/access"
)

type Input struct {
	Email     string   `json:"email"`
	Password  string   `json:"password"`
	Confirm   string   `json:"confirm"`
	Current   string   `json:"current"`
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	ID        string   `json:"id"`
	Theme     string   `json:"theme"`
	Others    bool     `json:"others"`
	Enabled   *bool    `json:"enabled"`
	Roles     []string `json:"roles"`
	Reason    string   `json:"reason"`
	Query     string   `json:"-"`
	Sort      string   `json:"-"`
	Direction string   `json:"-"`
	Role      string   `json:"-"`
	Status    string   `json:"-"`
	Action    string   `json:"-"`
	Target    string   `json:"-"`
	Outcome   string   `json:"-"`
	RequestID string   `json:"-"`
	Offset    int      `json:"-"`
}

type Result struct {
	Status int
	Body   map[string]any
	Cookie string
	Clear  bool
}

type operation struct {
	permission string
	recent     bool
	handler    func(*request) error
}
type request struct {
	ctx       context.Context
	tx        *sql.Tx
	vault     Vault
	actor     access.Account
	token     string
	in        Input
	out       Result
	subject   string
	target    string
	metadata  map[string]any
	event     string
	requestID string
	allow     func(string) bool
}
type problem struct {
	status int
	code   string
}

func (p problem) Error() string { return p.code }

var (
	denied      = problem{403, "forbidden"}
	invalid     = problem{422, "invalid_input"}
	credentials = problem{401, "invalid_credentials"}
	limited     = problem{429, "backoff"}
	inactive    = problem{401, "session_required"}
	recent      = problem{403, "reauth_required"}
	uuid        = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
)

func (r *request) row(stmt string, args ...any) *sql.Row {
	return r.tx.QueryRowContext(r.ctx, stmt, args...)
}
func (r *request) exec(stmt string, args ...any) error {
	_, err := r.tx.ExecContext(r.ctx, stmt, args...)
	return err
}
func (r *request) audit(event, outcome string) error {
	// Never serialize request data. Callers supply only fixed reason codes, flags
	// and role names that have already passed an allowlist.
	meta, err := json.Marshal(r.metadata)
	if err != nil {
		return err
	}
	target := r.subject
	if r.target != "" {
		target = r.target
	}
	if strings.HasPrefix(event, "admin.") && event != "admin.registration" && uuid.MatchString(r.in.ID) {
		// Resolve references server-side. Never copy an untrusted target into the audit trail.
		if err := r.row("SELECT coalesce((SELECT id::text FROM users WHERE id=$1),'')", r.in.ID).Scan(&target); err != nil {
			return err
		}
	}
	return r.exec(`INSERT INTO audit_logs(actor,subject,action,target,outcome,request_id,metadata)
 VALUES(NULLIF($1,'')::uuid,NULLIF($2,'')::uuid,$3,coalesce(NULLIF($7,''),'site'),$4,$5,$6::jsonb)`,
		r.actor.ID, r.subject, event, outcome, r.requestID, string(meta), target)
}

func (r *request) authorize(op operation) error {
	if op.permission == "public" {
		return nil
	}
	// Serialize changes to an account before re-reading status, roles and session.
	if strings.HasPrefix(r.event, "admin.") && op.recent {
		if err := r.exec("SELECT pg_advisory_xact_lock(hashtextextended('ds-panel/identity-admin',0))"); err != nil {
			return err
		}
	}
	if err := r.exec("SELECT id FROM users WHERE id=(SELECT user_id FROM sessions WHERE token_hash=$1) FOR UPDATE", hashToken(r.token)); err != nil {
		return err
	}
	account, err := access.Lookup(r.ctx, r.tx, hashToken(r.token))
	if err != nil {
		return err
	}
	if account.ID == "" {
		return inactive
	}
	r.actor = account
	r.subject = account.ID
	if !strings.HasPrefix(r.event, "admin.") && r.event != "session.revoke" && r.in.ID != "" && r.in.ID != account.ID {
		return denied
	}
	if !account.Has(op.permission) {
		return denied
	}
	if op.recent && !account.Recent {
		return recent
	}
	return nil
}

// Run binds state checks, effects and audit entries to a single transaction.
// A refused operation rolls back its effects before recording the denial.
func Run(ctx context.Context, db *sql.DB, vault Vault, token, event string, in Input, allow func(string) bool) (Result, error) {
	op, ok := operations[event]
	if !ok {
		return Result{Status: 404, Body: map[string]any{"error": "not_found"}}, nil
	}
	return run(ctx, db, vault, token, event, in, allow, op)
}

// Authorized serializes each actor's requests, revalidates membership and
// commits the domain mutation, session touch and audit record together.
// The callback returns a server-resolved audit target, never raw input.
func Authorized(ctx context.Context, db *sql.DB, token, event, permission string, handler func(*sql.Tx, access.Account) (map[string]any, string, error)) (Result, error) {
	return Audited(ctx, db, token, event, permission, false, func(tx *sql.Tx, actor access.Account, _ Audit) (map[string]any, string, error) {
		return handler(tx, actor)
	})
}

type Audit struct {
	RequestID string
	Metadata  map[string]any
}

func Audited(ctx context.Context, db *sql.DB, token, event, permission string, recent bool, handler func(*sql.Tx, access.Account, Audit) (map[string]any, string, error)) (Result, error) {
	op := operation{permission: permission, recent: recent, handler: func(r *request) error {
		body, target, err := handler(r.tx, r.actor, Audit{r.requestID, r.metadata})
		r.target = target
		var p access.Problem
		if errors.As(err, &p) {
			return problem{p.Status, p.Code}
		}
		r.out.Body = body
		return err
	}}
	return run(ctx, db, nil, token, event, Input{}, nil, op)
}

func run(ctx context.Context, db *sql.DB, vault Vault, token, event string, in Input, allow func(string) bool, op operation) (Result, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	r := &request{ctx: ctx, tx: tx, vault: vault, token: token, event: event, in: in, allow: allow, metadata: map[string]any{}, out: Result{Status: 200, Body: map[string]any{}}}
	if err := r.row("SELECT gen_random_uuid()").Scan(&r.requestID); err != nil {
		return Result{}, err
	}
	if err := r.exec("SAVEPOINT operation"); err != nil {
		return Result{}, err
	}
	err = r.authorize(op)
	if err == nil {
		err = op.handler(r)
	}
	if err != nil {
		var p problem
		if !errors.As(err, &p) {
			return Result{}, err
		}
		if err := r.exec("ROLLBACK TO operation"); err != nil {
			return Result{}, err
		}
		r.out = Result{Status: p.status, Body: map[string]any{"error": p.code}}
		outcome := "denied"
		if p == credentials || p == limited {
			outcome = "failure"
		}
		r.metadata = map[string]any{"reason": p.code}
		if err := r.audit(event, outcome); err != nil {
			return Result{}, err
		}
	} else {
		if r.actor.SessionID != "" {
			if err := r.exec("UPDATE sessions SET last_seen_at=now() WHERE id=$1 AND revoked_at IS NULL", r.actor.SessionID); err != nil {
				return Result{}, err
			}
		}
		if !strings.HasSuffix(event, ".read") {
			if err := r.audit(r.event, "success"); err != nil {
				return Result{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	return r.out, nil
}
