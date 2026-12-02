package server

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/config"
	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/database/dbtest"
	"github.com/tiller-router/tiller-router/internal/store"
)

func newLogWriterServer(t *testing.T) (*Server, *database.DB) {
	t.Helper()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	app := newTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080"}, db)
	return app, db
}

func writerRow(id string) logWrite {
	return logWrite{accountID: database.LocalAccountID, row: store.RequestLogInsert{
		ID:              id,
		ClientKeyID:     "ck-1",
		ClientName:      "client",
		RequestedModel:  "provider-a/model-a",
		Protocol:        "chat",
		HTTPStatus:      200,
		ClientRequestID: id,
		CreatedAt:       database.Now(),
	}}
}

// TestLogWriterBatchesAndFlushes verifies queued Activity rows are written in
// the background without the caller waiting.
func TestLogWriterBatchesAndFlushes(t *testing.T) {
	t.Parallel()
	app, db := newLogWriterServer(t)
	w := newLogWriter(app.scopeFor, app.logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.start(ctx)
	for i := 0; i < 3; i++ {
		w.enqueue(writerRow(fmt.Sprintf("w-%d", i)))
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var n int
		if err := activityDB(t, db).QueryRow(`SELECT count(*) FROM request_logs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("writer did not flush 3 rows, got %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	w.wait()
}

// TestLogWriterFlushesOnShutdown verifies rows queued right before shutdown are
// drained and committed.
func TestLogWriterFlushesOnShutdown(t *testing.T) {
	t.Parallel()
	app, db := newLogWriterServer(t)
	w := newLogWriter(app.scopeFor, app.logger)
	ctx, cancel := context.WithCancel(context.Background())
	w.start(ctx)
	w.enqueue(writerRow("shutdown-row"))
	cancel()
	w.wait()
	var n int
	if err := activityDB(t, db).QueryRow(`SELECT count(*) FROM request_logs WHERE id='shutdown-row'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("shutdown flush lost row: count=%d", n)
	}
}

// TestLogWriterDropsWhenQueueFull verifies a saturated queue drops rather than
// blocks the caller.
func TestLogWriterDropsWhenQueueFull(t *testing.T) {
	t.Parallel()
	w := newLogWriter(func(string) *store.Scope { return nil }, nil)
	for i := 0; i < logWriteQueueSize; i++ {
		w.enqueue(writerRow(fmt.Sprintf("q-%d", i)))
	}
	w.enqueue(writerRow("overflow"))
	if got := w.dropped.Load(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
}

func TestLogWriterBodyBudgetKeepsMetadata(t *testing.T) {
	t.Parallel()
	app, db := newLogWriterServer(t)
	w := newLogWriter(app.scopeFor, app.logger)
	body := strings.Repeat("x", maxLoggedBodyBytes)
	for i := range logWriteBodyBudget / len(body) {
		item := writerRow(fmt.Sprintf("with-body-%d", i))
		item.row.ResponseBody = &body
		w.enqueue(item)
	}
	overflow := writerRow("over-body-budget")
	overflow.row.RequestBody = &body
	overflow.row.RequestBodyTruncated = true
	overflow.row.Attempts = []store.RequestAttemptInsert{{Provider: "p", Model: "m", Result: "failed", ErrorBody: &body, ErrorBodyTruncated: true}}
	w.enqueue(overflow)
	if got := w.bodyBytes.Load(); got != logWriteBodyBudget {
		t.Fatalf("pending body bytes = %d", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.start(ctx)
	if err := w.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.bodyBytes.Load(); got != 0 {
		t.Fatalf("body budget was not released after flush: %d", got)
	}
	bodies, err := app.scopeFor(database.LocalAccountID).ActivityBodies(ctx, overflow.row.ID)
	if err != nil || bodies.RequestBody != nil || bodies.RequestBodyTruncated {
		t.Fatalf("overflow row must keep metadata only: %v", err)
	}
	attempts, err := app.scopeFor(database.LocalAccountID).ListRequestAttempts(ctx, overflow.row.ID)
	if err != nil || len(attempts) != 1 || attempts[0].ErrorBody != nil || attempts[0].ErrorBodyTruncated {
		t.Fatalf("overflow row must keep attempt metadata only: %v", err)
	}
	var retained int
	if err := activityDB(t, db).QueryRow(`SELECT count(*) FROM request_logs WHERE response_body IS NOT NULL`).Scan(&retained); err != nil || retained != logWriteBodyBudget/len(body) {
		t.Fatalf("within-budget bodies retained = %d: %v", retained, err)
	}
	cancel()
	w.wait()
}

func TestLogWriterStopRejectsEnqueueAndDrains(t *testing.T) {
	t.Parallel()
	app, db := newLogWriterServer(t)
	w := newLogWriter(app.scopeFor, app.logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.start(ctx)
	w.enqueue(writerRow("stop-row"))
	stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if err := w.stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	w.enqueue(writerRow("after-stop"))
	if got := w.stopped.Load(); got != 1 {
		t.Fatalf("stopped = %d, want 1", got)
	}
	var count int
	if err := activityDB(t, db).QueryRow(`SELECT count(*) FROM request_logs WHERE id IN ('stop-row','after-stop')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("drained rows = %d, want 1", count)
	}
}

func TestLogWriterDiscardBarrierFiltersDeletedKey(t *testing.T) {
	t.Parallel()
	app, db := newLogWriterServer(t)
	w := newLogWriter(app.scopeFor, app.logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.start(ctx)

	deleted := writerRow("deleted-key-row")
	deleted.row.ClientKeyID = "deleted-key"
	kept := writerRow("kept-key-row")
	kept.row.ClientKeyID = "kept-key"
	w.enqueue(deleted)
	w.enqueue(kept)

	st := app.storeHandle()
	if err := st.BeginActivityCleanup(database.LocalAccountID, "deleted-key"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteActivityRows(ctx, database.LocalAccountID, "deleted-key"); err != nil {
		t.Fatal(err)
	}
	if err := w.discardAndDrain(ctx, database.LocalAccountID, "deleted-key"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteActivityRows(ctx, database.LocalAccountID, "deleted-key"); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireActivityCleanup(database.LocalAccountID, "deleted-key"); err != nil {
		t.Fatal(err)
	}

	var deletedCount, keptCount int
	activity := activityDB(t, db)
	if err := activity.QueryRow(`SELECT count(*) FROM request_logs WHERE id='deleted-key-row'`).Scan(&deletedCount); err != nil {
		t.Fatal(err)
	}
	if err := activity.QueryRow(`SELECT count(*) FROM request_logs WHERE id='kept-key-row'`).Scan(&keptCount); err != nil {
		t.Fatal(err)
	}
	if deletedCount != 0 || keptCount != 1 {
		t.Fatalf("deleted=%d kept=%d, want deleted=0 kept=1", deletedCount, keptCount)
	}

	w.enqueue(deleted)
	if err := w.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := activity.QueryRow(`SELECT count(*) FROM request_logs WHERE id='deleted-key-row'`).Scan(&deletedCount); err != nil {
		t.Fatal(err)
	}
	if deletedCount != 0 {
		t.Fatalf("late deleted row count=%d, want 0", deletedCount)
	}
}

// TestLogWriterStopAfterExpiredContextStillDrains proves a stop attempt whose
// context already expired (the HTTP drain used the whole shutdown budget) does
// not lose queued rows: a second stop with a fresh context completes the flush.
func TestLogWriterStopAfterExpiredContextStillDrains(t *testing.T) {
	t.Parallel()
	app, db := newLogWriterServer(t)
	w := newLogWriter(app.scopeFor, app.logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.start(ctx)
	w.enqueue(writerRow("late-row"))
	expired, expire := context.WithCancel(context.Background())
	expire()
	_ = w.stop(expired)
	fresh, freshCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer freshCancel()
	if err := w.stop(fresh); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := activityDB(t, db).QueryRow(`SELECT count(*) FROM request_logs WHERE id='late-row'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("row lost after an expired stop: count=%d", n)
	}
}
