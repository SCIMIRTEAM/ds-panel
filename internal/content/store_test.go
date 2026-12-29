package content_test

import (
	"os"
	"testing"
	"time"

	"ds-panel/db/migrations"
	"ds-panel/internal/access"
	"ds-panel/internal/content"
	"ds-panel/internal/testpg"
)

func setupContentPG(t *testing.T) (content.Store, access.Account) {
	t.Helper()
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	pg.DB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"CREATE SCHEMA ds_panel",
		"SET search_path TO ds_panel,pg_catalog",
		migrations.Initial,
		`INSERT INTO installation(site_id,install_id,db_identity,installed_at,environment) VALUES(gen_random_uuid(),gen_random_uuid(),'test',now(),'demo')`,
		`INSERT INTO site_settings(key,value) VALUES('currency','CNY'),('environment','demo')`,
		migrations.Identity,
		migrations.Catalog,
		migrations.Ledger,
		migrations.Upstream,
		migrations.Plugins,
		migrations.Payments,
		migrations.GenericRest,
		migrations.SupportContent,
	} {
		if _, err := pg.DB.Exec(stmt); err != nil {
			t.Fatalf("schema setup failed: %v", err)
		}
	}
	var uid string
	if err := pg.DB.QueryRow(`INSERT INTO users(email_norm,password_hash,display_name) VALUES('ops@example.invalid','h','Ops') RETURNING id::text`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	actor := access.Account{ID: uid, Email: "ops@example.invalid", Name: "Ops", Permissions: []string{"content.manage"}}
	return content.Store{DB: pg.DB}, actor
}

func TestAnnouncementSchedulingAudienceWithdrawAndExpiry(t *testing.T) {
	st, actor := setupContentPG(t)
	ctx := t.Context()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	reqID := "11111111-1111-4111-8111-111111111111"

	// Invalid expire_at <= publish_at must fail.
	if _, err := st.Save(ctx, actor, content.SaveInput{
		Title: "Bad window", Body: "body", Audience: "public", Action: "schedule",
		PublishAt: t0.Add(2 * time.Hour).Format(time.RFC3339),
		ExpireAt:  t0.Add(1 * time.Hour).Format(time.RFC3339),
	}, t0, reqID); err == nil {
		t.Fatal("expected expire_at <= publish_at to fail")
	}

	// 1. Public pinned scheduled announcement: publishes at t0+1h, expires at t0+3h.
	sched, err := st.Save(ctx, actor, content.SaveInput{
		Title: "计划维护通知", Body: "将于 11:00 维护", Audience: "public", Pinned: true, Action: "schedule",
		PublishAt: t0.Add(1 * time.Hour).Format(time.RFC3339),
		ExpireAt:  t0.Add(3 * time.Hour).Format(time.RFC3339),
	}, t0, reqID)
	if err != nil || sched.State != "scheduled" {
		t.Fatalf("schedule failed: %+v %v", sched, err)
	}

	// 2. Authenticated-only immediately published announcement.
	authOnly, err := st.Save(ctx, actor, content.SaveInput{
		Title: "登录用户专属通知", Body: "仅登录用户可见", Audience: "authenticated", Pinned: false, Action: "publish",
	}, t0, reqID)
	if err != nil || authOnly.State != "published" {
		t.Fatalf("publish authOnly failed: %+v %v", authOnly, err)
	}

	// At t0: anonymous sees 0 (scheduled not live yet, authOnly is authenticated); logged-in sees authOnly.
	anon, err := st.ListVisible(ctx, t0, false)
	if err != nil || len(anon) != 0 {
		t.Fatalf("at t0 anonymous expected 0, got %d (%v)", len(anon), err)
	}
	authed, err := st.ListVisible(ctx, t0, true)
	if err != nil || len(authed) != 1 || authed[0].ID != authOnly.ID {
		t.Fatalf("at t0 authenticated expected authOnly, got %+v (%v)", authed, err)
	}

	// At t0+1h: scheduled goes live on time AND pinned comes BEFORE authOnly!
	t1 := t0.Add(1 * time.Hour)
	anon, err = st.ListVisible(ctx, t1, false)
	if err != nil || len(anon) != 1 || anon[0].ID != sched.ID {
		t.Fatalf("at t1 anonymous expected sched, got %+v (%v)", anon, err)
	}
	authed, err = st.ListVisible(ctx, t1, true)
	if err != nil || len(authed) != 2 || authed[0].ID != sched.ID || authed[1].ID != authOnly.ID {
		t.Fatalf("at t1 authenticated expected [sched(pinned), authOnly], got %+v", authed)
	}

	// SyncSchedule at t1 promotes scheduled -> published and emits announcement.published.
	pubN, expN, err := st.SyncSchedule(ctx, t1)
	if err != nil || pubN != 1 || expN != 0 {
		t.Fatalf("SyncSchedule at t1 = (%d,%d,%v), want (1,0,nil)", pubN, expN, err)
	}

	// Withdraw authOnly immediately removes it from authenticated view.
	wd, err := st.Withdraw(ctx, actor, content.ActionInput{ID: authOnly.ID, Version: authOnly.Version}, t1, reqID)
	if err != nil || wd.State != "withdrawn" {
		t.Fatalf("withdraw failed: %+v %v", wd, err)
	}
	authed, err = st.ListVisible(ctx, t1, true)
	if err != nil || len(authed) != 1 || authed[0].ID != sched.ID {
		t.Fatalf("after withdraw expected only sched, got %+v", authed)
	}

	// At t0+3h: sched expires automatically; SyncSchedule marks it expired.
	t3 := t0.Add(3 * time.Hour)
	anon, err = st.ListVisible(ctx, t3, false)
	if err != nil || len(anon) != 0 {
		t.Fatalf("at t3 expected 0 active, got %+v", anon)
	}
	pubN, expN, err = st.SyncSchedule(ctx, t3)
	if err != nil || pubN != 0 || expN != 1 {
		t.Fatalf("SyncSchedule at t3 = (%d,%d,%v), want (0,1,nil)", pubN, expN, err)
	}

	// Invalid filter/sort rejected.
	if _, err := st.ListAdmin(ctx, actor, content.AdminFilter{Sort: "title; DROP TABLE announcements"}, t3); err == nil {
		t.Fatal("expected invalid sort key to be rejected")
	}
}
