package monitor

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/go-github/v60/github"
	"github.com/jackc/pgx/v5"
)

const maxPayload = 5 << 20

var deliveryID = regexp.MustCompile(`^[a-zA-Z0-9-]{1,100}$`)

func (s Store) decodeRun(payload []byte) (*github.WorkflowRunEvent, error) {
	var event github.WorkflowRunEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	if event.GetInstallation().GetID() != s.InstallationID || !s.belongs(event.GetRepo()) ||
		!validRun(event.GetRepo().GetID(), event.GetWorkflowRun()) {
		return nil, errors.New("invalid installation, repository or run")
	}
	return &event, nil
}

// Webhook authenticates the exact bytes before parsing or accepting work.
func (s Store) Webhook(secret []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPayload))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "payload too large", 413)
			} else {
				http.Error(w, "invalid body", 400)
			}
			return
		}
		sig, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
		supplied, err := hex.DecodeString(sig)
		mac := hmac.New(sha256.New, secret)
		mac.Write(payload)
		if len(secret) == 0 || !ok || err != nil || !hmac.Equal(mac.Sum(nil), supplied) {
			http.Error(w, "invalid signature", 401)
			return
		}
		kind, id := r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
		if !deliveryID.MatchString(id) || !json.Valid(payload) {
			http.Error(w, "invalid delivery", 400)
			return
		}
		switch kind {
		case "ping":
			w.WriteHeader(204)
			return
		case "workflow_run":
			if _, err := s.decodeRun(payload); err != nil {
				http.Error(w, "invalid workflow event", 422)
				return
			}
		default:
			http.Error(w, "unsupported event", 422)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		_, err = s.DB.Exec(ctx, `INSERT INTO webhook_events(delivery_id,event_type,payload)
 VALUES ($1,$2,$3) ON CONFLICT(delivery_id) DO NOTHING`, id, kind, payload)
		if err != nil {
			http.Error(w, "delivery storage unavailable", 503)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// processOne uses a transaction as the lease. A crash rolls back both the
// projection and the acknowledgement, making the row immediately available.
func (s Store) processOne(ctx context.Context) (bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var id string
	var payload []byte
	err = tx.QueryRow(ctx, `SELECT delivery_id,payload FROM webhook_events
 WHERE state='pending' AND available_at<=now() AND event_type='workflow_run'
 ORDER BY available_at LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A savepoint lets us persist bounded retry state even after a SQL error.
	err = pgx.BeginFunc(ctx, tx, func(work pgx.Tx) error {
		event, err := s.decodeRun(payload)
		if err != nil {
			return err
		}
		if err = saveRepo(ctx, work, event.GetRepo(), false); err != nil {
			return err
		}
		return saveRun(ctx, work, event.GetRepo().GetID(), event.GetWorkflowRun(), false)
	})
	if err != nil {
		_, err = tx.Exec(ctx, `UPDATE webhook_events SET attempts=attempts+1,
 state=CASE WHEN attempts>=5 THEN 'failed' ELSE 'pending' END,
 available_at=now()+interval '1 second' * power(2,attempts),last_error='projection failed'
 WHERE delivery_id=$1`, id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE webhook_events SET attempts=attempts+1,state='processed',
 processed_at=now(),last_error=NULL WHERE delivery_id=$1`, id)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// Work drains one local transaction at a time, backing off on database failure.
func (s Store) Work(ctx context.Context) {
	for ctx.Err() == nil {
		job, cancel := context.WithTimeout(ctx, 5*time.Second)
		found, err := s.processOne(job)
		cancel()
		if err == nil && found {
			continue
		}
		delay := time.Second
		if err != nil && ctx.Err() == nil {
			slog.Warn("webhook queue unavailable")
			delay = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
